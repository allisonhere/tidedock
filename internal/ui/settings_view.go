package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/tideui"
)

// The Settings overlay follows TideMail's design: a quiet sidebar whose active
// section is an accent-coloured capitalised word with a rail, and a detail pane
// of "label  control" rows where focus is a left rail (no highlight fill),
// toggles are ●/○ dots, cycled values show ‹› chevrons, every setting carries a
// one-line hint, and the footer is a single lowercase hint line.

// settingsChrome is the handful of colours the settings rows are drawn in, all
// on the modal's own surface so no cell falls back to the terminal background.
type settingsChrome struct {
	bg, accent, text, muted, field lipgloss.Color
	plain                          bool
}

func newSettingsChrome(renderer tideui.Renderer) settingsChrome {
	theme := renderer.Styles.Theme
	bg, ok := renderer.Styles.OverlayBody.GetBackground().(lipgloss.Color)
	if !ok || bg == "" {
		bg = theme.Bg
	}
	text := readableText(theme.Fg, bg, 4.5)
	accent := theme.BorderFocus
	if accent == "" {
		accent = theme.OverlayBorder
	}
	return settingsChrome{
		bg:     bg,
		accent: accentReadableOn(accent, bg, 4.5),
		text:   text,
		muted:  mutedText(text, bg),
		field:  mixColors(bg, text, 0.12),
		plain:  renderer.Styles.PlainUI,
	}
}

func (c settingsChrome) style(fg lipgloss.Color) lipgloss.Style {
	return lipgloss.NewStyle().Background(c.bg).Foreground(fg)
}

// pad truncates s to width and fills the rest with the modal surface.
func (c settingsChrome) pad(s string, width int) string {
	s = ansi.Truncate(s, max(0, width), "")
	if gap := width - lipgloss.Width(s); gap > 0 {
		s += lipgloss.NewStyle().Background(c.bg).Render(strings.Repeat(" ", gap))
	}
	return s
}

// settingsLabelWidth is the label column's width for a pane of the given width.
func settingsLabelWidth(width int) int {
	if width < 34 {
		return max(10, width/2)
	}
	return min(28, max(22, width/2+4))
}

// settingsHint is the one-line description shown under a setting.
func settingsHint(row settingsRow) string {
	switch row.label {
	case "Graph style":
		return "how CPU, memory and network history is drawn: wave, blocks, braille, bars or gauge"
	case "Graph color":
		return "gradient shades by value, metric colours each metric, mono uses one colour"
	case "Show deltas":
		return "show the change since the last sample next to each stat"
	case "Stats refresh":
		return "how often container stats are polled"
	case "Log color":
		return "full colours every part of a line; severity, http and mono colour less"
	case "Log health color":
		return "tint log lines by the container's health"
	case "Default pane":
		return "what the activity pane shows when WhatTheDock starts"
	case "Start in dashboard":
		return "open the dashboard instead of the container view on launch"
	case "Modal shadow":
		return "draw a drop shadow behind overlays"
	case "Vim mode":
		return "Vim motions in the create and edit forms"
	case "AI provider":
		return "which service explains problems and drafts compose files"
	case "AI model":
		return "leave blank to use the provider's default model"
	case "AI API key":
		return "stored in the settings file; shown masked"
	case "AI base URL":
		return "endpoint of an OpenAI-compatible server"
	case "App log":
		return "on keeps this session's log in memory; save also writes it to a file"
	case "View app log":
		return "WhatTheDock's own status and error messages"
	case "About WhatTheDock":
		return "version, build and credits"
	case "View changelog":
		return "what changed in each release"
	case "Reset defaults":
		return "stages the default settings; ctrl+s saves them"
	case "Check for update":
		return "asks GitHub for the newest release and offers to install it"
	}
	return ""
}

func (m Model) settingsHintLines(c settingsChrome, row settingsRow, focused bool, width int) []string {
	hint := settingsHint(row)
	if hint == "" {
		return nil
	}
	prefix := "  · "
	if c.plain {
		prefix = "  "
	}
	fg := c.muted
	style := c.style(fg).Faint(true)
	if focused {
		style = c.style(c.text)
	}
	lines := wrapHelpText(hint, max(1, width-lipgloss.Width(prefix)))
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		lead := prefix
		if i > 0 {
			lead = strings.Repeat(" ", lipgloss.Width(prefix))
		}
		out = append(out, c.pad(style.Render(lead+line), width))
	}
	return out
}

// settingsControl renders row's right-hand control in controlW cells.
func (m Model) settingsControl(c settingsChrome, row settingsRow, focused, editing bool, controlW int) string {
	switch {
	case editing:
		field := " " + m.settingsEditValueWithCaret(row) + " "
		return c.style(c.text).Background(c.field).Render(ansi.Truncate(field, max(1, controlW-1), ""))
	case row.kind == settingsRowAction:
		badgeBg, badgeFg := c.field, c.muted
		if focused {
			badgeBg, badgeFg = c.accent, accentReadableOn(c.text, c.accent, 4.5)
		}
		badge := lipgloss.NewStyle().Background(badgeBg).Foreground(badgeFg).Bold(focused).Render(" enter ")
		// Only the update check has something to report beside the badge; "view"
		// and "apply" say nothing the label doesn't.
		if row.action != settingsActionCheckUpdate {
			return badge
		}
		return badge + c.style(c.muted).Render("  "+row.value)
	case row.kind == settingsRowText || row.kind == settingsRowSecretText:
		value := row.value
		fg := c.text
		if strings.HasPrefix(value, "(") {
			fg = c.muted
		}
		style := c.style(fg)
		if focused {
			style = style.Background(c.field)
		}
		return style.Render(" " + ansi.Truncate(value, max(1, controlW-2), "…") + " ")
	case row.value == "on" || row.value == "off":
		on := row.value == "on"
		glyph, glyphFg, wordFg := "○", c.muted, c.muted
		if c.plain {
			glyph = "( )"
		}
		if on {
			glyph, glyphFg, wordFg = "●", c.accent, c.text
			if c.plain {
				glyph = "(x)"
			}
		} else if focused {
			wordFg = c.text
		}
		return c.style(glyphFg).Render(glyph) + c.style(wordFg).Render(" "+row.value)
	default:
		return m.settingsPicker(c, row.value, focused, min(controlW, 30))
	}
}

// settingsPicker is a cycled value with the ‹› affordance pinned at its right.
func (m Model) settingsPicker(c settingsChrome, value string, focused bool, width int) string {
	chevrons := "‹›"
	if c.plain {
		chevrons = "<>"
	}
	chevronW := lipgloss.Width(chevrons) + 1
	valueFg, valueBg, chevronFg := c.muted, c.bg, c.muted
	if focused {
		valueFg, valueBg, chevronFg = c.text, c.field, c.accent
	}
	value = " " + ansi.Truncate(value, max(1, width-chevronW-3), "…") + " "
	left := lipgloss.NewStyle().Background(valueBg).Foreground(valueFg).Render(value)
	gap := max(1, width-lipgloss.Width(left)-chevronW)
	return left + c.style(c.text).Render(strings.Repeat(" ", gap)) +
		c.style(chevronFg).Bold(focused).Render(chevrons) + c.style(c.text).Render(" ")
}

func (m Model) settingsOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(92, max(44, m.width-8))
	contentWidth := width - 4
	// Too narrow for a sidebar: the pane gets the full width and its title row
	// doubles as the section switcher (j/k while it is selected).
	compact := contentWidth < 56
	sideWidth := clamp(contentWidth/4, 14, 18)
	paneWidth := contentWidth - sideWidth - 3
	if compact {
		sideWidth, paneWidth = 0, contentWidth
	}
	c := newSettingsChrome(renderer)

	settingsRows := m.settingsRows()
	sections := settingsSections(settingsRows)
	active := settingsSectionIndex(sections, m.settingsCursor)

	blank := func(w int) string { return c.pad("", w) }

	var side []string
	for i, section := range sections {
		selected := i == active
		label, fg, bold := section.title, c.muted, false
		if selected {
			label, fg, bold = strings.ToUpper(section.title), c.accent, true
		}
		rail := renderer.SoftRail(selected && !m.settingsPaneFocus, c.bg)
		row := rail + c.style(fg).Bold(bold).Render(ansi.Truncate(label, max(1, sideWidth-lipgloss.Width(rail)-1), "…"))
		if i > 0 {
			side = append(side, blank(sideWidth))
		}
		side = append(side, c.pad(row, sideWidth))
	}

	var lines []string
	cursorLine := 0
	if len(sections) > 0 {
		section := sections[active]
		titleRail := renderer.SoftRail(m.settingsPaneFocus, c.bg)
		title := c.style(c.accent).Bold(true).Render(section.title)
		if compact {
			titleRail = renderer.SoftRail(!m.settingsPaneFocus, c.bg)
			title = c.style(c.accent).Bold(true).Render(fmt.Sprintf("‹ %s ›", section.title)) +
				c.style(c.muted).Render(fmt.Sprintf("  %d/%d", active+1, len(sections)))
		}
		lines = append(lines, c.pad(titleRail+title, paneWidth), blank(paneWidth))
		labelW := settingsLabelWidth(paneWidth)
		for i := section.start; i < section.end; i++ {
			row := settingsRows[i]
			focused := m.settingsPaneFocus && i == m.settingsCursor
			editing := m.settingsEditingField == row.label
			if i == m.settingsCursor {
				cursorLine = len(lines)
			}
			rail := renderer.SoftRail(focused, c.bg)
			labelFg := c.muted
			if focused {
				labelFg = c.text
			}
			labelCell := c.pad(c.style(labelFg).Render(ansi.Truncate(row.label, max(1, labelW-1), "…")), labelW)
			controlW := max(1, paneWidth-lipgloss.Width(rail)-labelW)
			control := c.pad(m.settingsControl(c, row, focused, editing, controlW), controlW)
			lines = append(lines, rail+labelCell+control)
			lines = append(lines, m.settingsHintLines(c, row, focused, paneWidth)...)
			lines = append(lines, blank(paneWidth))
		}
	}

	// The row list is cursor-driven, so the viewport auto-follows the
	// cursor (windowAroundCursor, the same convention the Copy overlay
	// uses) instead of needing separate scroll keys/state.
	budget := m.settingsBodyBudget()
	rowBudget := budget
	if len(lines) > budget {
		rowBudget = max(1, budget-2)
	}
	start, end := windowAroundCursor(len(lines), cursorLine, rowBudget)
	pane := make([]string, 0, end-start+2)
	if start > 0 {
		pane = append(pane, c.pad(c.style(c.muted).Render(fmt.Sprintf("  ▲ %d more", start)), paneWidth))
	}
	pane = append(pane, lines[start:end]...)
	if end < len(lines) {
		pane = append(pane, c.pad(c.style(c.muted).Render(fmt.Sprintf("  ▼ %d more", len(lines)-end)), paneWidth))
	}

	height := max(len(side), len(pane))
	divider := c.pad(c.style(c.muted).Render(" │"), 3)
	rows := make([]string, height)
	for i := range rows {
		left, right := blank(sideWidth), blank(paneWidth)
		if i < len(side) {
			left = side[i]
		}
		if i < len(pane) {
			right = pane[i]
		}
		if compact {
			rows[i] = right
		} else {
			rows[i] = left + divider + right
		}
	}
	visible := []string{strings.Join(rows, "\n")}
	if m.settingsPath != "" {
		visible = append(visible, "", renderer.Styles.DetailMeta.Width(contentWidth).Render("Config  "+m.settingsPath))
	}
	visible = append(visible, "", m.settingsFooter(renderer, contentWidth))
	content := renderer.RenderSoftBody(width, strings.Join(visible, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "settings", Content: content, Width: width})
	return &overlay
}

func (m Model) settingsFooter(renderer tideui.Renderer, width int) string {
	switch {
	case m.settingsEditingField != "":
		return renderer.RenderSoftHints(width,
			tideui.SoftHint{Key: "enter", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		)
	case m.settingsPaneFocus:
		return renderer.RenderSoftHints(width,
			tideui.SoftHint{Key: "↑↓", Label: "field"},
			tideui.SoftHint{Key: "‹›", Label: "change"},
			tideui.SoftHint{Key: "ctrl+s", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "sections"},
		)
	default:
		return renderer.RenderSoftHints(width,
			tideui.SoftHint{Key: "↑↓", Label: "section"},
			tideui.SoftHint{Key: "→", Label: "edit"},
			tideui.SoftHint{Key: "ctrl+s", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		)
	}
}
