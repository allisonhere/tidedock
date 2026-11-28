// Package registry lists image tags from a Docker Registry v2 API so the UI
// can offer a registry browser (pick a repository, pick a tag, pull it).
//
// Authentication follows the registry's own challenge: a 401 carrying
// "WWW-Authenticate: Bearer realm=…" is answered by fetching a token from that
// realm (anonymously, or with the saved login when there is one), and a Basic
// challenge is answered with the saved login. Docker Hub is handled up front
// because it always wants a token, even for public repositories.
package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var (
	// ErrAuthRequired means the registry wants credentials and none are saved.
	ErrAuthRequired = errors.New("registry: authentication required (no saved login)")
	// ErrAuthFailed means the registry rejected the saved login.
	ErrAuthFailed = errors.New("registry: the saved login was rejected")
)

// Endpoints of Docker Hub. Variables so tests can point them at a local server.
var (
	hubRegistryHost = "registry-1.docker.io"
	hubAuthURL      = "https://auth.docker.io/token"
)

// Login looks up the saved credentials for a registry host (see LoginHost).
type Login func(host string) (user, password string, ok bool)

// Client lists tags from a Docker Registry v2 API.
type Client struct {
	// HTTP is the transport; nil means http.DefaultClient.
	HTTP *http.Client
	// Login supplies saved credentials; nil means anonymous only.
	Login Login
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// SplitRef splits an image reference into its registry host and repository
// path, applying Docker's defaults: a missing host is Docker Hub, and a
// single-segment repository on Docker Hub gets the "library/" prefix
// ("nginx" -> host "docker.io", repo "library/nginx"). A first segment is
// treated as a host only when it contains '.', ':', or is "localhost". Any
// tag or digest on the reference is dropped.
func SplitRef(ref string) (host, repo string) {
	ref = strings.TrimSpace(ref)
	host = "docker.io"
	repo = ref
	if first, rest, ok := strings.Cut(ref, "/"); ok &&
		(strings.ContainsAny(first, ".:") || first == "localhost") {
		host = first
		repo = rest
	}
	if i := strings.Index(repo, "@"); i >= 0 {
		repo = repo[:i]
	}
	if i := strings.LastIndex(repo, ":"); i >= 0 && !strings.Contains(repo[i:], "/") {
		repo = repo[:i]
	}
	if isDockerHub(host) && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	return host, repo
}

func isDockerHub(host string) bool {
	switch host {
	case "docker.io", "registry-1.docker.io", "index.docker.io":
		return true
	}
	return false
}

// LoginHost is the key a login is saved under: Docker Hub's aliases all
// collapse to "docker.io", every other host is lower-cased.
func LoginHost(host string) string {
	if isDockerHub(host) {
		return "docker.io"
	}
	return strings.ToLower(host)
}

func baseURL(host string) string {
	if isDockerHub(host) {
		host = hubRegistryHost
	}
	if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.") {
		return "http://" + host
	}
	return "https://" + host
}

// ListTags returns the tags of the repository named by ref, in the order the
// registry reports them. An empty list is not an error.
func (c Client) ListTags(ctx context.Context, ref string) ([]string, error) {
	host, repo := SplitRef(ref)
	if repo == "" || repo == "library/" {
		return nil, fmt.Errorf("registry: %q is not a valid repository", ref)
	}
	user, pass, hasLogin := "", "", false
	if c.Login != nil {
		user, pass, hasLogin = c.Login(LoginHost(host))
	}
	tagsURL := baseURL(host) + "/v2/" + repo + "/tags/list?n=" + strconv.Itoa(tagsPageSize)

	authorization := ""
	if isDockerHub(host) {
		token, err := c.bearerToken(ctx, hubAuthURL, "registry.docker.io", "repository:"+repo+":pull", user, pass, hasLogin)
		if err != nil {
			return nil, err
		}
		authorization = "Bearer " + token
	}

	resp, err := c.get(ctx, tagsURL, authorization)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && authorization == "" {
		challenge := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		scheme, params := parseChallenge(challenge)
		switch scheme {
		case "bearer":
			scope := params["scope"]
			if scope == "" {
				scope = "repository:" + repo + ":pull"
			}
			token, err := c.bearerToken(ctx, params["realm"], params["service"], scope, user, pass, hasLogin)
			if err != nil {
				return nil, err
			}
			authorization = "Bearer " + token
		case "basic":
			if !hasLogin {
				return nil, ErrAuthRequired
			}
			authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
		default:
			return nil, ErrAuthRequired
		}
		resp, err = c.get(ctx, tagsURL, authorization)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		if hasLogin {
			return nil, ErrAuthFailed
		}
		return nil, ErrAuthRequired
	case http.StatusNotFound:
		return nil, errors.New("registry: repository not found")
	default:
		return nil, fmt.Errorf("registry: tags returned %s", resp.Status)
	}
	tags, next, err := decodeTagsPage(resp)
	if err != nil {
		return nil, err
	}
	first, _ := url.Parse(tagsURL)
	for page := 1; next != "" && page < maxTagsPages; page++ {
		// Never follow a Link to another host: the request carries our token.
		if u, err := url.Parse(next); err != nil || first == nil || u.Host != first.Host {
			break
		}
		more, following, err := c.nextTagsPage(ctx, next, authorization)
		if err != nil {
			break // keep what was read; the list may be incomplete
		}
		tags = append(tags, more...)
		next = following
	}
	return tags, nil
}

// Registries paginate the tag list; ask for big pages and follow Link
// headers, but stop at maxTagsPages*tagsPageSize tags.
const (
	tagsPageSize = 200
	maxTagsPages = 10
)

func (c Client) nextTagsPage(ctx context.Context, u, authorization string) ([]string, string, error) {
	resp, err := c.get(ctx, u, authorization)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("registry: tags returned %s", resp.Status)
	}
	return decodeTagsPage(resp)
}

// decodeTagsPage reads one tags/list response and the absolute URL of the next
// page from its Link header ("" when this is the last page).
func decodeTagsPage(resp *http.Response) (tags []string, next string, err error) {
	var out struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, "", fmt.Errorf("registry: decode tags: %w", err)
	}
	return out.Tags, nextLink(resp), nil
}

// nextLink extracts rel="next" from a Link header like
// `</v2/x/tags/list?last=b&n=200>; rel="next"`, resolved against the request.
func nextLink(resp *http.Response) string {
	for _, header := range resp.Header.Values("Link") {
		for _, part := range strings.Split(header, ",") {
			target, params, ok := strings.Cut(part, ";")
			if !ok || !strings.Contains(strings.ReplaceAll(params, " ", ""), `rel="next"`) {
				continue
			}
			target = strings.Trim(strings.TrimSpace(target), "<>")
			ref, err := url.Parse(target)
			if err != nil || resp.Request == nil {
				return ""
			}
			return resp.Request.URL.ResolveReference(ref).String()
		}
	}
	return ""
}

func (c Client) get(ctx context.Context, u, authorization string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	return resp, nil
}

// bearerToken fetches a pull token from a registry's token realm, with the
// saved login when there is one and anonymously otherwise.
func (c Client) bearerToken(ctx context.Context, realm, service, scope, user, pass string, hasLogin bool) (string, error) {
	if realm == "" {
		return "", ErrAuthRequired
	}
	u, err := url.Parse(realm)
	if err != nil {
		return "", fmt.Errorf("registry: bad token realm %q", realm)
	}
	q := u.Query()
	if service != "" {
		q.Set("service", service)
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	if hasLogin {
		req.SetBasicAuth(user, pass)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("registry: auth: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		if hasLogin {
			return "", ErrAuthFailed
		}
		return "", ErrAuthRequired
	default:
		return "", fmt.Errorf("registry: auth returned %s", resp.Status)
	}
	var out struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("registry: decode auth response: %w", err)
	}
	if out.Token != "" {
		return out.Token, nil
	}
	if out.AccessToken != "" {
		return out.AccessToken, nil
	}
	return "", errors.New("registry: auth returned no token")
}

// parseChallenge parses a WWW-Authenticate header into its lower-cased scheme
// and its key="value" parameters. Commas inside quoted values (a scope like
// "repository:a:pull,push") do not split a parameter.
func parseChallenge(header string) (scheme string, params map[string]string) {
	params = map[string]string{}
	scheme, rest, _ := strings.Cut(strings.TrimSpace(header), " ")
	scheme = strings.ToLower(scheme)
	var part strings.Builder
	quoted := false
	flush := func() {
		if k, v, ok := strings.Cut(part.String(), "="); ok {
			params[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
		}
		part.Reset()
	}
	for _, r := range rest {
		switch {
		case r == '"':
			quoted = !quoted
			part.WriteRune(r)
		case r == ',' && !quoted:
			flush()
		default:
			part.WriteRune(r)
		}
	}
	flush()
	return scheme, params
}
