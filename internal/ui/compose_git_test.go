package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsComposeFileName(t *testing.T) {
	cases := map[string]bool{
		"docker-compose.yml":  true,
		"docker-compose.yaml": true,
		"compose.yml":         true,
		"compose.yaml":        true,
		"app-compose.yml":     true,
		"COMPOSE.YML":         true,
		"Dockerfile":          false,
		"README.md":           false,
	}
	for name, want := range cases {
		if got := isComposeFileName(name); got != want {
			t.Fatalf("isComposeFileName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestFindComposeFilesSkipsGitDir(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{".git", "sub"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"compose.yml", "sub/docker-compose.yaml", ".git/compose.yml", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := findComposeFiles(dir)
	if err != nil {
		t.Fatalf("findComposeFiles err = %v", err)
	}
	if got := strings.Join(files, ","); got != "compose.yml,sub/docker-compose.yaml" {
		t.Fatalf("files = %v, want [compose.yml sub/docker-compose.yaml] (skipping .git)", files)
	}
}

func TestIsGitURL(t *testing.T) {
	for _, u := range []string{
		"https://github.com/foo/bar.git",
		"https://gitlab.com/foo/bar",
		"git@github.com:foo/bar.git",
		"ssh://git@host/repo",
	} {
		if !isGitURL(u) {
			t.Fatalf("isGitURL(%q) = false, want true", u)
		}
	}
	if isGitURL("/home/user/repo") {
		t.Fatal("isGitURL(local path) = true, want false")
	}
}
