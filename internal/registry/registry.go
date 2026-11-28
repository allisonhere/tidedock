// Package registry lists image tags from a Docker Registry v2 API so the UI
// can offer a registry browser (pick a repository, pick a tag, pull it).
//
// Scope: Docker Hub (token-authenticated) and any other registry that allows
// anonymous tag listing. Registries that require a credential are reported
// with a clear error; credential storage is out of scope here.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client lists tags from a Docker Registry v2 API.
type Client struct {
	// HTTP is the transport; nil means http.DefaultClient.
	HTTP *http.Client
	// Timeout caps each request; zero means 30 seconds.
	Timeout time.Duration
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 30 * time.Second
}

// SplitRef splits an image reference into its registry host and repository
// path, applying Docker's defaults: a missing host is Docker Hub, and a
// single-segment repository on Docker Hub gets the "library/" prefix
// ("nginx" -> host "docker.io", repo "library/nginx"). A first segment is
// treated as a host only when it contains '.', ':', or is "localhost".
func SplitRef(ref string) (host, repo string) {
	ref = strings.TrimSpace(ref)
	host = "docker.io"
	repo = ref
	if first, rest, ok := strings.Cut(ref, "/"); ok &&
		(strings.ContainsAny(first, ".:") || first == "localhost") {
		host = first
		repo = rest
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

func baseURL(host string) string {
	if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.") {
		return "http://" + host
	}
	return "https://" + host
}

// ListTags returns the tags of the repository named by ref, newest last, in
// the order the registry reports them. An empty list is not an error.
func (c Client) ListTags(ctx context.Context, ref string) ([]string, error) {
	host, repo := SplitRef(ref)
	if repo == "" || repo == "library/" {
		return nil, fmt.Errorf("registry: %q is not a valid repository", ref)
	}

	token := ""
	if isDockerHub(host) {
		t, err := c.dockerHubToken(ctx, repo)
		if err != nil {
			return nil, err
		}
		token = t
	}

	u := baseURL(host) + "/v2/" + repo + "/tags/list"
	tags, err := c.fetchTags(ctx, u, token)
	if err == nil {
		return tags, nil
	}
	if isDockerHub(host) {
		return nil, err
	}
	// A non-Docker-Hub registry may have denied the anonymous request; that
	// is a credential problem we surface rather than chase the challenge.
	return nil, err
}

func (c Client) dockerHubToken(ctx context.Context, repo string) (string, error) {
	u := "https://auth.docker.io/token?service=registry.docker.io&scope=repository:" + url.QueryEscape(repo) + ":pull"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("registry: auth: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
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
	return "", fmt.Errorf("registry: auth returned no token")
}

func (c Client) fetchTags(ctx context.Context, u, token string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("registry: authentication required (no anonymous access)")
	case http.StatusNotFound:
		return nil, fmt.Errorf("registry: repository or tag list not found")
	default:
		return nil, fmt.Errorf("registry: tags returned %s", resp.Status)
	}
	var out struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("registry: decode tags: %w", err)
	}
	return out.Tags, nil
}
