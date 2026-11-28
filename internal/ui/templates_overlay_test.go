package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/templates"
)

func templatesModel(t *testing.T) Model {
	t.Helper()
	m := testModel()
	m.width, m.height = 120, 40
	m.settingsPath = filepath.Join(t.TempDir(), "settings.json")
	return m
}

func TestTemplatesOpenFilterAndShowDetails(t *testing.T) {
	m := templatesModel(t)
	m, _ = feed(t, m, keyRunes("t"))
	if m.overlay != overlayTemplates || len(m.templateList) != len(templates.Builtin()) {
		t.Fatalf("overlay=%v templates=%d, want the picker with the built-ins", m.overlay, len(m.templateList))
	}
	m = typeInto(t, m, "postgres")
	if got := m.filteredTemplates(); len(got) != 2 {
		t.Fatalf("filter 'postgres' = %d templates, want PostgreSQL and Adminer (its description mentions it)", len(got))
	}
	m = typeInto(t, m, " alpine")
	items := m.filteredTemplates()
	if len(items) != 1 || items[0].Title != "PostgreSQL" {
		t.Fatalf("filter 'postgres alpine' = %+v, want just PostgreSQL", items)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"PostgreSQL", "postgres:16-alpine", "POSTGRES_PASSWORD (set it)", "Set POSTGRES_PASSWORD before creating"} {
		if !strings.Contains(view, want) {
			t.Fatalf("picker view missing %q:\n%s", want, view)
		}
	}
	m = typeInto(t, m, "zzz")
	if !strings.Contains(ansi.Strip(m.View()), "No template matches") {
		t.Fatal("an unmatched filter should say so")
	}
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.overlay != overlayTemplates {
		t.Fatalf("enter with nothing selected: cmd=%v overlay=%v, want to stay put", cmd != nil, m.overlay)
	}
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay != overlayNone {
		t.Fatalf("overlay = %v after esc, want closed", m.overlay)
	}
}

func TestChoosingATemplateOpensThePrefilledCreateForm(t *testing.T) {
	m := templatesModel(t)
	m, _ = feed(t, m, keyRunes("t"))
	m = typeInto(t, m, "minio")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	if m.overlay != overlayCreate {
		t.Fatalf("overlay = %v, want the create form", m.overlay)
	}
	d := m.createDraft
	if d.Mode != createModeStandalone || d.Image != "minio/minio:latest" || d.ContainerName != "minio" {
		t.Fatalf("draft mode=%v image=%q name=%q", d.Mode, d.Image, d.ContainerName)
	}
	if d.Ports != "9000:9000, 9001:9001" || d.Mounts != "minio-data:/data" {
		t.Fatalf("ports=%q mounts=%q", d.Ports, d.Mounts)
	}
	if !strings.Contains(d.Env, "MINIO_ROOT_USER=") || !strings.Contains(d.Env, "MINIO_ROOT_PASSWORD=") {
		t.Fatalf("env = %q, want both variables present and blank", d.Env)
	}
	if d.Command != `server /data --console-address ":9001"` {
		t.Fatalf("command = %q", d.Command)
	}
	if !strings.Contains(m.status, "MINIO_ROOT_PASSWORD") {
		t.Fatalf("status = %q, want the template's note so it is read before confirming", m.status)
	}
	// The prefilled ports and mounts must be valid for the form's own parsers.
	if _, err := parseCreatePorts(d.Ports); err != nil {
		t.Fatalf("template ports don't parse: %v", err)
	}
	if _, err := parseCreateMounts(d.Mounts); err != nil {
		t.Fatalf("template mounts don't parse: %v", err)
	}
	if _, err := parseCreateEnv(d.Env); err != nil {
		t.Fatalf("template env doesn't parse: %v", err)
	}
}

func TestEveryBuiltinTemplateProducesAValidDraft(t *testing.T) {
	for _, tpl := range templates.Builtin() {
		m := templatesModel(t)
		updated, _ := m.useTemplate(tpl)
		d := updated.(Model).createDraft
		if _, err := parseCreatePorts(d.Ports); err != nil {
			t.Fatalf("%s: ports %q: %v", tpl.Title, d.Ports, err)
		}
		if _, err := parseCreateMounts(d.Mounts); err != nil {
			t.Fatalf("%s: mounts %q: %v", tpl.Title, d.Mounts, err)
		}
		if _, err := parseCreateEnv(d.Env); err != nil {
			t.Fatalf("%s: env %q: %v", tpl.Title, d.Env, err)
		}
		if d.Image != tpl.Image || d.ContainerName == "" {
			t.Fatalf("%s: image=%q name=%q", tpl.Title, d.Image, d.ContainerName)
		}
	}
}

func TestUserTemplatesFileIsListedAndBrokenFileIsReported(t *testing.T) {
	m := templatesModel(t)
	path := templates.Path(m.settingsPath)
	good := `{"templates":[{"type":1,"title":"Ghost","image":"ghost:5","categories":["blog"],"ports":["2368/tcp"]},{"type":2,"title":"stack","image":"x"}]}`
	if err := os.WriteFile(path, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	opened, _ := feed(t, m, keyRunes("t"))
	if len(opened.templateList) != len(templates.Builtin())+1 {
		t.Fatalf("templates = %d, want built-ins plus Ghost", len(opened.templateList))
	}
	if !strings.Contains(opened.templateNote, "1 entry in templates.json skipped") {
		t.Fatalf("note = %q, want the skipped stack template counted", opened.templateNote)
	}
	opened = typeInto(t, opened, "ghost")
	opened, _ = feed(t, opened, tea.KeyMsg{Type: tea.KeyEnter})
	if opened.createDraft.Image != "ghost:5" || opened.createDraft.Ports != "2368:2368/tcp" {
		t.Fatalf("draft image=%q ports=%q, want the user template prefilled", opened.createDraft.Image, opened.createDraft.Ports)
	}

	if err := os.WriteFile(path, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken, _ := feed(t, m, keyRunes("t"))
	if len(broken.templateList) != len(templates.Builtin()) || !strings.Contains(broken.templateNote, "templates.json") {
		t.Fatalf("templates=%d note=%q, want the built-ins and an error naming the file", len(broken.templateList), broken.templateNote)
	}
}

func TestTemplatesCursorMovesAndClamps(t *testing.T) {
	m := templatesModel(t)
	m, _ = feed(t, m, keyRunes("t"))
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if m.templateCursor != 0 {
		t.Fatalf("cursor = %d, want clamped at 0", m.templateCursor)
	}
	for range len(m.templateList) + 5 {
		m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyDown})
	}
	if m.templateCursor != len(m.templateList)-1 {
		t.Fatalf("cursor = %d, want clamped at the last template", m.templateCursor)
	}
	m = typeInto(t, m, "n") // typing resets to the top of the filtered list
	if m.templateCursor != 0 {
		t.Fatalf("cursor = %d after typing, want 0", m.templateCursor)
	}
}

// modalHeight is how many screen lines lie between the picker's title and its
// hint line in the rendered view; the chrome around them is fixed, so if this
// changes the whole modal has resized.
func modalHeight(t *testing.T, m Model) int {
	t.Helper()
	title, hint := -1, -1
	for i, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(line, "whatthedock · templates") {
			title = i
		}
		if strings.Contains(line, "open create form") {
			hint = i
		}
	}
	if title < 0 || hint < 0 {
		t.Fatalf("picker title/hint not found (title=%d hint=%d):\n%s", title, hint, ansi.Strip(m.View()))
	}
	return hint - title
}

func TestTemplatesModalKeepsAStaticHeightWhileScrollingAndFiltering(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {100, 30}, {80, 24}} {
		m := templatesModel(t)
		m.width, m.height = size[0], size[1]
		m, _ = feed(t, m, keyRunes("t"))
		want := modalHeight(t, m)

		// Every cursor position, including the ones that scroll the list.
		for range len(m.templateList) + 2 {
			m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyDown})
			if got := modalHeight(t, m); got != want {
				t.Fatalf("%dx%d: height %d at cursor %d, want %d", size[0], size[1], got, m.templateCursor, want)
			}
		}
		// Filters that leave many, a few, one, and no templates.
		for _, query := range []string{"e", "data", "minio", "postgres alpine", "zzzz", ""} {
			m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
			m = typeInto(t, m, query)
			if got := modalHeight(t, m); got != want {
				t.Fatalf("%dx%d: height %d for filter %q, want %d", size[0], size[1], got, query, want)
			}
		}
	}
}

func TestTemplatesModalHeightIgnoresTheNoteLine(t *testing.T) {
	m := templatesModel(t)
	m, _ = feed(t, m, keyRunes("t"))
	without := modalHeight(t, m)
	m.templateNote = "1 entry in templates.json skipped (only container templates are supported)"
	if got := modalHeight(t, m); got != without {
		t.Fatalf("height %d with a note, %d without; the note line must be reserved either way", got, without)
	}
}
