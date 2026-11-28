package registry

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitRef(t *testing.T) {
	cases := []struct {
		in         string
		host, repo string
	}{
		{"nginx", "docker.io", "library/nginx"},
		{"nginx:1.25", "docker.io", "library/nginx"},
		{"library/nginx", "docker.io", "library/nginx"},
		{"linuxserver/radarr:latest", "docker.io", "linuxserver/radarr"},
		{"docker.io/team/app", "docker.io", "team/app"},
		{"myregistry.example.com/team/app", "myregistry.example.com", "team/app"},
		{"localhost:5000/foo", "localhost:5000", "foo"},
		{"localhost:5000/foo:2", "localhost:5000", "foo"},
		{"quay.io/prometheus/prometheus@sha256:abc", "quay.io", "prometheus/prometheus"},
	}
	for _, c := range cases {
		host, repo := SplitRef(c.in)
		if host != c.host || repo != c.repo {
			t.Fatalf("SplitRef(%q) = %q, %q; want %q, %q", c.in, host, repo, c.host, c.repo)
		}
	}
}

func TestLoginHostCollapsesDockerHubAliases(t *testing.T) {
	for _, h := range []string{"docker.io", "index.docker.io", "registry-1.docker.io"} {
		if got := LoginHost(h); got != "docker.io" {
			t.Fatalf("LoginHost(%q) = %q, want docker.io", h, got)
		}
	}
	if got := LoginHost("GHCR.io"); got != "ghcr.io" {
		t.Fatalf("LoginHost(GHCR.io) = %q, want ghcr.io", got)
	}
}

func TestParseChallengeKeepsCommasInsideQuotes(t *testing.T) {
	scheme, p := parseChallenge(`Bearer realm="https://auth.example/token",service="reg",scope="repository:a/b:pull,push"`)
	if scheme != "bearer" || p["realm"] != "https://auth.example/token" || p["service"] != "reg" || p["scope"] != "repository:a/b:pull,push" {
		t.Fatalf("scheme=%q params=%v", scheme, p)
	}
}

func basic(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

func hostOf(srv *httptest.Server) string { return strings.TrimPrefix(srv.URL, "http://") }

func TestListTagsAnonymousRegistry(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v2/team/app/tags/list" {
			t.Fatalf("path = %q, want /v2/team/app/tags/list", r.URL.Path)
		}
		w.Write([]byte(`{"name":"team/app","tags":["1.0","2.0","latest"]}`))
	}))
	defer srv.Close()

	tags, err := Client{}.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil {
		t.Fatalf("ListTags err = %v", err)
	}
	if strings.Join(tags, ",") != "1.0,2.0,latest" || gotAuth != "" {
		t.Fatalf("tags=%v auth=%q, want all three tags with no Authorization header", tags, gotAuth)
	}
}

// bearerRegistry models ghcr/quay-style auth: the tags endpoint answers 401
// with a Bearer challenge, and the token endpoint hands out a token either
// anonymously (public repos) or only to the right Basic credentials.
func bearerRegistry(t *testing.T, requireLogin bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if requireLogin && r.Header.Get("Authorization") != basic("me", "secret") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("scope") != "repository:team/app:pull" {
				t.Errorf("token scope = %q", r.URL.Query().Get("scope"))
			}
			w.Write([]byte(`{"token":"tok123"}`))
		case "/v2/team/app/tags/list":
			if r.Header.Get("Authorization") != "Bearer tok123" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="reg",scope="repository:team/app:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(`{"tags":["a","b"]}`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	return srv
}

func TestListTagsAnswersBearerChallengeAnonymously(t *testing.T) {
	srv := bearerRegistry(t, false)
	defer srv.Close()
	tags, err := Client{}.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil || strings.Join(tags, ",") != "a,b" {
		t.Fatalf("tags=%v err=%v, want [a b] via an anonymous token", tags, err)
	}
}

func TestListTagsUsesSavedLoginForBearerRealm(t *testing.T) {
	srv := bearerRegistry(t, true)
	defer srv.Close()
	host := hostOf(srv)

	_, err := Client{}.ListTags(context.Background(), host+"/team/app")
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("no login: err = %v, want ErrAuthRequired", err)
	}

	good := Client{Login: func(h string) (string, string, bool) { return "me", "secret", h == host }}
	tags, err := good.ListTags(context.Background(), host+"/team/app")
	if err != nil || len(tags) != 2 {
		t.Fatalf("good login: tags=%v err=%v", tags, err)
	}

	bad := Client{Login: func(string) (string, string, bool) { return "me", "wrong", true }}
	if _, err := bad.ListTags(context.Background(), host+"/team/app"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("bad login: err = %v, want ErrAuthFailed", err)
	}
}

func TestListTagsAnswersBasicChallenge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != basic("me", "secret") {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"tags":["x"]}`))
	}))
	defer srv.Close()

	if _, err := (Client{}).ListTags(context.Background(), hostOf(srv)+"/team/app"); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("no login: err = %v, want ErrAuthRequired", err)
	}
	c := Client{Login: func(string) (string, string, bool) { return "me", "secret", true }}
	tags, err := c.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil || len(tags) != 1 {
		t.Fatalf("tags=%v err=%v, want [x]", tags, err)
	}
}

func TestListTagsDockerHubFetchesTokenFirst(t *testing.T) {
	var tokenAuth, tagsAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			tokenAuth = r.Header.Get("Authorization")
			if r.URL.Query().Get("service") != "registry.docker.io" || r.URL.Query().Get("scope") != "repository:library/nginx:pull" {
				t.Errorf("token query = %v", r.URL.Query())
			}
			w.Write([]byte(`{"token":"hubtok"}`))
		case strings.HasSuffix(r.URL.Path, "/v2/library/nginx/tags/list"):
			tagsAuth = r.Header.Get("Authorization")
			w.Write([]byte(`{"tags":["1.25","latest"]}`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()
	oldHost, oldAuth := hubRegistryHost, hubAuthURL
	hubRegistryHost, hubAuthURL = hostOf(srv), srv.URL+"/token"
	defer func() { hubRegistryHost, hubAuthURL = oldHost, oldAuth }()

	c := Client{Login: func(h string) (string, string, bool) { return "me", "secret", h == "docker.io" }}
	tags, err := c.ListTags(context.Background(), "nginx:1.25")
	if err != nil || strings.Join(tags, ",") != "1.25,latest" {
		t.Fatalf("tags=%v err=%v", tags, err)
	}
	if tokenAuth != basic("me", "secret") {
		t.Fatalf("token request Authorization = %q, want the saved Docker Hub login", tokenAuth)
	}
	if tagsAuth != "Bearer hubtok" {
		t.Fatalf("tags request Authorization = %q, want Bearer hubtok", tagsAuth)
	}
}

func TestListTagsFollowsLinkPagination(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		switch r.URL.Query().Get("last") {
		case "":
			w.Header().Set("Link", `</v2/team/app/tags/list?last=b&n=200>; rel="next"`)
			w.Write([]byte(`{"tags":["a","b"]}`))
		case "b":
			w.Header().Set("Link", `</v2/team/app/tags/list?last=d&n=200>; rel="next"`)
			w.Write([]byte(`{"tags":["c","d"]}`))
		default:
			w.Write([]byte(`{"tags":["e"]}`))
		}
	}))
	defer srv.Close()

	tags, err := Client{}.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil || strings.Join(tags, ",") != "a,b,c,d,e" {
		t.Fatalf("tags=%v err=%v, want all three pages in order", tags, err)
	}
	if !strings.Contains(queries[0], "n=200") {
		t.Fatalf("first request query = %q, want a page size", queries[0])
	}
}

func TestListTagsDoesNotFollowLinkToAnotherHostOrSendItTheToken(t *testing.T) {
	var otherHit bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHit = true
		w.Write([]byte(`{"tags":["evil"]}`))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<`+other.URL+`/v2/team/app/tags/list?last=a>; rel="next"`)
		w.Write([]byte(`{"tags":["a"]}`))
	}))
	defer srv.Close()

	tags, err := Client{}.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil || strings.Join(tags, ",") != "a" || otherHit {
		t.Fatalf("tags=%v err=%v otherHit=%v, want only the first host's page", tags, err, otherHit)
	}
}

func TestListTagsKeepsEarlierPagesWhenALaterOneFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("last") != "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Link", `</v2/team/app/tags/list?last=b>; rel="next"`)
		w.Write([]byte(`{"tags":["a","b"]}`))
	}))
	defer srv.Close()
	tags, err := Client{}.ListTags(context.Background(), hostOf(srv)+"/team/app")
	if err != nil || strings.Join(tags, ",") != "a,b" {
		t.Fatalf("tags=%v err=%v, want the first page kept", tags, err)
	}
}
