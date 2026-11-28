package ui

import (
	"fmt"
	"strings"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/templates"
)

// The templates overlay is the "deploy something common" entry point: type to
// filter the template list, Enter opens the ordinary create form prefilled
// from the highlighted template. Nothing is created until that form is
// confirmed, so every field stays editable first.

func (m Model) openTemplates() (tea.Model, tea.Cmd) {
	all, skipped, err := templates.Load(m.settingsPath)
	m.templateList = all
	m.templateFilter, m.templateCursor = "", 0
	m.templateNote = ""
	switch {
	case err != nil:
		m.templateNote = "error: " + err.Error()
	case skipped > 0:
		noun := "entries"
		if skipped == 1 {
			noun = "entry"
		}
		m.templateNote = fmt.Sprintf("%d %s in templates.json skipped (only container templates are supported)", skipped, noun)
	}
	m.overlay = overlayTemplates
	return m, nil
}

func (m Model) filteredTemplates() []templates.Template {
	return templates.Filter(m.templateList, m.templateFilter)
}

func (m Model) handleTemplatesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.filteredTemplates()
	last := max(0, len(items)-1)
	switch msg.String() {
	case "esc":
		m.overlay = overlayNone
	case "up", "ctrl+p":
		m.templateCursor = clamp(m.templateCursor-1, 0, last)
	case "down", "ctrl+n":
		m.templateCursor = clamp(m.templateCursor+1, 0, last)
	case "pgup":
		m.templateCursor = clamp(m.templateCursor-5, 0, last)
	case "pgdown":
		m.templateCursor = clamp(m.templateCursor+5, 0, last)
	case "backspace":
		m.templateFilter = dropLastRune(m.templateFilter)
		m.templateCursor = 0
	case "ctrl+u":
		m.templateFilter, m.templateCursor = "", 0
	case "enter":
		if len(items) == 0 {
			return m, nil
		}
		return m.useTemplate(items[clamp(m.templateCursor, 0, last)])
	default:
		if len(msg.Runes) > 0 {
			m.templateFilter += string(msg.Runes)
			m.templateCursor = 0
		}
	}
	return m, nil
}

// useTemplate opens the create form prefilled from t. Secrets stay blank (the
// built-in set never fills them); the template's note, if any, is shown in the
// status line so it is read before the form is confirmed.
func (m Model) useTemplate(t templates.Template) (tea.Model, tea.Cmd) {
	draft := m.defaultCreateDraft()
	draft.Mode = createModeStandalone
	draft.Image = t.Image
	draft.ContainerName = t.ContainerName()
	draft.Service = draft.ContainerName
	draft.Command = t.Command
	draft.Ports = strings.Join(t.Ports, ", ")
	draft.Mounts = strings.Join(t.Mounts, ", ")
	env := make([]string, 0, len(t.Env))
	for _, e := range t.Env {
		env = append(env, e.Name+"="+e.Value)
	}
	draft.Env = formatEnvEntries(env)
	if t.Restart != "" {
		draft.Restart = t.Restart
	}
	m.openCreateOverlayWithDraft(draft)
	m.status, m.statusErr = "template "+t.Title+": review the fields, then confirm", false
	if t.Note != "" {
		m.status = "template " + t.Title + ": " + t.Note
	}
	return m, nil
}

func (m Model) templatesOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(100, max(56, m.width-8))
	contentWidth := width - 4
	items := m.filteredTemplates()
	last := max(0, len(items)-1)
	cursor := clamp(m.templateCursor, 0, last)

	lines := []string{
		renderer.Styles.InputFocused.Width(max(20, contentWidth-4)).Render(m.templateFilter),
		"",
	}
	if len(items) == 0 {
		lines = append(lines, "No template matches "+fmt.Sprintf("%q", m.templateFilter)+".")
	} else {
		budget := max(3, min(10, m.softOverlayBodyBudget()-12))
		start, end := visibleRange(len(items), cursor, budget)
		for i := start; i < end; i++ {
			lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     items[i].Title,
				Suffix:   items[i].Category,
				Selected: i == cursor,
			}, contentWidth))
		}
		if len(items) > end-start {
			lines = append(lines, renderer.Styles.DetailMeta.Render(fmt.Sprintf("templates %d-%d of %d", start+1, end, len(items))))
		}
		lines = append(lines, "")
		lines = append(lines, templateDetailLines(renderer, items[cursor], contentWidth)...)
	}
	if m.templateNote != "" {
		lines = append(lines, "", ansi.Truncate(m.templateNote, max(1, contentWidth), "…"))
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "type", Label: "filter"},
		tideui.SoftHint{Key: "↑/↓", Label: "choose"},
		tideui.SoftHint{Key: "enter", Label: "open create form"},
		tideui.SoftHint{Key: "esc", Label: "close"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "templates", Content: content, Width: width})
	return &overlay
}

func templateDetailLines(renderer tideui.Renderer, t templates.Template, width int) []string {
	meta := renderer.Styles.DetailMeta.Width(width)
	var lines []string
	if t.Description != "" {
		lines = append(lines, meta.Render(t.Description))
	}
	lines = append(lines, meta.Render("Image   "+t.Image))
	if len(t.Ports) > 0 {
		lines = append(lines, meta.Render("Ports   "+strings.Join(t.Ports, "  ")))
	}
	if len(t.Mounts) > 0 {
		lines = append(lines, meta.Render("Mounts  "+strings.Join(t.Mounts, "  ")))
	}
	if len(t.Env) > 0 {
		names := make([]string, 0, len(t.Env))
		for _, e := range t.Env {
			name := e.Name
			if e.Value == "" {
				name += " (set it)"
			}
			names = append(names, name)
		}
		lines = append(lines, meta.Render("Env     "+strings.Join(names, "  ")))
	}
	if t.Note != "" {
		lines = append(lines, meta.Render("Note    "+t.Note))
	}
	return lines
}
