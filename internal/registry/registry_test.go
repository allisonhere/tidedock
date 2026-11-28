package registry

import (
	"context"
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
		{"library/nginx", "docker.io", "library/nginx"},
		{"linuxserver/radarr", "docker.io", "linuxserver/radarr"},
		{"docker.io/team/app", "docker.io", "team/app"},
		{"myregistry.example.com/team/app", "myregistry.example.com", "team/app"},
		{"localhost:5000/foo", "localhost:5000", "foo"},
		{"quay.io/prometheus/prometheus", "quay.io", "prometheus/prometheus"},
	}
	for _, c := range cases {
		host, repo := SplitRef(c.in)
		if host != c.host || repo != c.repo {
			t.Fatalf("SplitRef(%q) = %q, %q; want %q, %q", c.in, host, repo, c.host, c.repo)
		}
	}
}

func TestListTagsAnonymousRegistry(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v2/team/app/tags/list" {
			t.Fatalf("path = %q, want /v2/team/app/tags/list", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"name":"team/app","tags":["1.0","2.0","latest"]}`))
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	c := Client{HTTP: srv.Client()}
	tags, err := c.ListTags(context.Background(), host+"/team/app")
	if err != nil {
		t.Fatalf("ListTags err = %v", err)
	}
	if strings.Join(tags, ",") != "1.0,2.0,latest" {
		t.Fatalf("tags = %v, want [1.0 2.0 latest]", tags)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization header = %q, want empty for anonymous registry", gotAuth)
	}
}

func TestListTagsRequiresAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	c := Client{HTTP: srv.Client()}
	if _, err := c.ListTags(context.Background(), host+"/private/app"); err == nil {
		t.Fatal("ListTags on auth-required registry returned nil error, want error")
	}
}
