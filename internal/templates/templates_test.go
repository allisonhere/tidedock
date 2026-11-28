package templates

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBuiltinTemplatesAreWellFormed(t *testing.T) {
	portRe := regexp.MustCompile(`^\d{1,5}:\d{1,5}(/(tcp|udp))?$`)
	secretRe := regexp.MustCompile(`(?i)PASSWORD|SECRET|TOKEN|_KEY`)
	seen := map[string]bool{}
	for _, tpl := range Builtin() {
		if tpl.Title == "" || tpl.Image == "" || tpl.Description == "" {
			t.Fatalf("incomplete template: %+v", tpl)
		}
		name := tpl.ContainerName()
		if name == "" || seen[name] {
			t.Fatalf("%s: container name %q is empty or duplicated", tpl.Title, name)
		}
		seen[name] = true
		for _, p := range tpl.Ports {
			if !portRe.MatchString(p) {
				t.Fatalf("%s: port %q is not host:container[/proto]", tpl.Title, p)
			}
		}
		for _, m := range tpl.Mounts {
			parts := strings.Split(m, ":")
			if len(parts) < 2 || !strings.HasPrefix(parts[1], "/") {
				t.Fatalf("%s: mount %q is not source:/target", tpl.Title, m)
			}
		}
		hasSecret := false
		for _, e := range tpl.Env {
			if secretRe.MatchString(e.Name) {
				hasSecret = true
				if e.Value != "" {
					t.Fatalf("%s: %s ships a pre-filled value; secrets must be left blank", tpl.Title, e.Name)
				}
			}
		}
		if hasSecret && tpl.Note == "" {
			t.Fatalf("%s needs a secret but has no note telling the user to set it", tpl.Title)
		}
	}
}

func TestContainerNameSlug(t *testing.T) {
	cases := map[string]string{
		"Uptime Kuma":      "uptime-kuma",
		"  My App (v2)! ":  "my-app-v2",
		"Nginx":            "nginx",
		"a__b.c":           "a__b.c",
		"***":              "",
		"Café Server":      "caf-server",
		"leading - and -x": "leading-and-x",
	}
	for in, want := range cases {
		if got := (Template{Title: in}).ContainerName(); got != want {
			t.Fatalf("ContainerName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFilterMatchesEveryWordAcrossFields(t *testing.T) {
	all := []Template{
		{Title: "Nginx", Category: "Web server", Image: "nginx:alpine", Description: "proxy"},
		{Title: "Postgres", Category: "Database", Image: "postgres:16", Description: "sql"},
		{Title: "Adminer", Category: "Database", Image: "adminer", Description: "database ui"},
	}
	if got := Filter(all, ""); len(got) != 3 {
		t.Fatalf("empty query returned %d, want all 3", len(got))
	}
	if got := Filter(all, "DATABASE"); len(got) != 2 {
		t.Fatalf("category query returned %d, want 2 (case-insensitive)", len(got))
	}
	if got := Filter(all, "database ui"); len(got) != 1 || got[0].Title != "Adminer" {
		t.Fatalf("two-word query returned %+v, want only Adminer", got)
	}
	if got := Filter(all, "alpine"); len(got) != 1 || got[0].Title != "Nginx" {
		t.Fatalf("image query returned %+v, want Nginx", got)
	}
	if got := Filter(all, "nothing-matches"); len(got) != 0 {
		t.Fatalf("got %+v, want none", got)
	}
}

const portainerV2 = `{
  "version": "2",
  "templates": [
    {"type": 1, "title": "Ghost", "description": "Blog", "categories": ["blog", "cms"],
     "image": "ghost:5", "restart_policy": "always",
     "ports": ["2368/tcp", "8080:80/tcp", "53/udp", "9000"],
     "env": [{"name": "url", "label": "URL", "default": "http://x"}, {"name": "", "label": "ignored"}],
     "volumes": [{"container": "/var/lib/ghost/content"}, {"container": "/cfg", "bind": "/srv/cfg", "readonly": true}]},
    {"type": 2, "title": "A swarm stack", "image": "x"},
    {"type": 3, "title": "A compose stack", "repository": {"url": "https://example.com/r"}},
    {"type": 1, "title": "Windows only", "image": "win", "platform": "windows"},
    {"type": 1, "title": "No image"},
    {"type": 1, "image": "no-title"},
    "not an object"
  ]
}`

func TestParsePortainerV2KeepsContainerTemplatesAndCountsSkips(t *testing.T) {
	got, skipped, err := ParsePortainer([]byte(portainerV2))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || skipped != 6 {
		t.Fatalf("kept %d skipped %d, want 1 kept and 6 skipped (2 stacks, windows, no image, no title, junk)", len(got), skipped)
	}
	g := got[0]
	if g.Title != "Ghost" || g.Image != "ghost:5" || g.Category != "blog" || g.Restart != "always" {
		t.Fatalf("template = %+v", g)
	}
	if strings.Join(g.Ports, ",") != "2368:2368/tcp,8080:80/tcp,53:53/udp,9000:9000" {
		t.Fatalf("ports = %v, want container-only ports expanded and host:container kept", g.Ports)
	}
	if len(g.Env) != 1 || g.Env[0].Name != "url" || g.Env[0].Value != "http://x" {
		t.Fatalf("env = %+v, want the one named variable", g.Env)
	}
	if strings.Join(g.Mounts, ",") != "ghost-content:/var/lib/ghost/content,/srv/cfg:/cfg:ro" {
		t.Fatalf("mounts = %v, want an auto-named volume and a read-only bind", g.Mounts)
	}
}

func TestParsePortainerAcceptsABareArrayAndRejectsGarbage(t *testing.T) {
	got, _, err := ParsePortainer([]byte(`[{"title":"Old","image":"old:1"}]`))
	if err != nil || len(got) != 1 || got[0].Title != "Old" {
		t.Fatalf("v1 array: got=%+v err=%v", got, err)
	}
	if _, _, err := ParsePortainer([]byte(`{"nope": true}`)); err == nil {
		t.Fatal("an object with no templates key parsed without error")
	}
	if _, _, err := ParsePortainer([]byte(`<html>`)); err == nil {
		t.Fatal("non-JSON parsed without error")
	}
}

func TestLoadCombinesBuiltinsWithTheUserFile(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")

	all, skipped, err := Load(settings)
	if err != nil || skipped != 0 || len(all) != len(Builtin()) {
		t.Fatalf("no file: n=%d skipped=%d err=%v, want just the built-ins and no error", len(all), skipped, err)
	}

	if err := os.WriteFile(Path(settings), []byte(portainerV2), 0o644); err != nil {
		t.Fatal(err)
	}
	all, skipped, err = Load(settings)
	if err != nil || skipped != 6 || len(all) != len(Builtin())+1 || all[len(all)-1].Title != "Ghost" {
		t.Fatalf("with file: n=%d skipped=%d err=%v, want built-ins then Ghost", len(all), skipped, err)
	}

	if err := os.WriteFile(Path(settings), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	all, _, err = Load(settings)
	if err == nil || !strings.Contains(err.Error(), "templates.json") || len(all) != len(Builtin()) {
		t.Fatalf("broken file: n=%d err=%v, want the built-ins plus an error naming the file", len(all), err)
	}

	if all, _, err := Load(""); err != nil || len(all) != len(Builtin()) {
		t.Fatalf("no settings path: n=%d err=%v", len(all), err)
	}
}
