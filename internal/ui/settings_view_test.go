package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func settingsView(t *testing.T, width, height int, paneFocus bool, row string) string {
	t.Helper()
	model := testModel()
	model.width, model.height = width, height
	model.openSettingsOverlay()
	if row != "" {
		focusSettingsRow(&model, row)
	}
	model.settingsPaneFocus = paneFocus
	return ansi.Strip(model.View())
}

// The sidebar names the active section in capitals and the rest quietly, with
// the rail only while the sidebar has focus.
func TestSettingsSidebarMarksTheActiveSection(t *testing.T) {
	view := settingsView(t, 110, 40, false, "")
	if !strings.Contains(view, "▌ STATS") {
		t.Fatalf("sidebar should mark the active section with a rail and capitals:\n%s", view)
	}
	for _, quiet := range []string{"Logs", "Behavior", "Maintenance"} {
		if !strings.Contains(view, quiet) {
			t.Fatalf("sidebar lost %q:\n%s", quiet, view)
		}
	}
	if strings.Contains(view, "▌ Graph style") {
		t.Fatal("no field should carry the focus rail while the sidebar is focused")
	}
}

// In the pane, focus is a rail on the field; toggles are dots, cycled values
// have chevrons, and every setting says what it does.
func TestSettingsPaneRendersTideMailStyleControls(t *testing.T) {
	view := settingsView(t, 110, 40, true, "Graph style")
	for name, want := range map[string]string{
		"focus rail on the field": "▌ Graph style",
		"cycled value chevrons":   "‹›",
		"toggle dot":              "● on",
		"a setting's hint":        "how CPU, memory and network history is drawn",
		"lowercase footer":        "ctrl+s save",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %s (%q):\n%s", name, want, view)
		}
	}
}

func TestSettingsOffToggleShowsAnEmptyDot(t *testing.T) {
	model := testModel()
	model.width, model.height = 110, 60
	model.settings.ShowDeltas = false
	model.openSettingsOverlay()
	model.settingsPaneFocus = true
	if view := ansi.Strip(model.View()); !strings.Contains(view, "○ off") {
		t.Fatalf("an off toggle should read ○ off:\n%s", view)
	}
}

// Without room for a sidebar the title row is the section switcher.
func TestSettingsNarrowLayoutKeepsTheSectionSwitcher(t *testing.T) {
	view := settingsView(t, 60, 30, true, "AI API key")
	if !strings.Contains(view, "‹ AI ›") || !strings.Contains(view, "AI API key") {
		t.Fatalf("narrow settings lost the switcher or the field:\n%s", view)
	}
}
