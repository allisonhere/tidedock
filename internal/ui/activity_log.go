package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/domain"
)

// The activity log is the answer to "what just happened to my containers?":
// the Docker event stream the app already follows (to refresh itself) is also
// kept, newest first, for a scrollable view. It is in memory only — it holds
// what happened since WhatTheDock started, not Docker's full history.

// activityLogCap bounds the log; the oldest entries are dropped past it.
const activityLogCap = 300

type activityEntry struct {
	Time   time.Time
	Action string
	Name   string
	ID     domain.ResourceID
}

// recordActivity appends one Docker event. exec_* events are skipped: every
// `docker exec` (and this app's own shell, `e`) produces three of them and
// they bury the lifecycle events people are looking for.
func (m *Model) recordActivity(event domain.ContainerEvent) {
	if strings.HasPrefix(event.Action, "exec_") {
		return
	}
	name := event.Name
	if name == "" {
		for _, ctr := range m.snapshotContainers() {
			if ctr.ID == event.ID {
				name = ctr.DisplayName()
				break
			}
		}
	}
	if name == "" {
		name = event.ID.ID
		if len(name) > 12 {
			name = name[:12]
		}
	}
	when := event.Time
	if when.IsZero() {
		when = time.Now()
	}
	m.activityLog = append(m.activityLog, activityEntry{Time: when, Action: event.Action, Name: name, ID: event.ID})
	if over := len(m.activityLog) - activityLogCap; over > 0 {
		m.activityLog = append([]activityEntry(nil), m.activityLog[over:]...)
	}
}

func (m Model) openActivityLog() (tea.Model, tea.Cmd) {
	m.overlay = overlayActivity
	m.activityScroll = 0
	return m, nil
}

// activityLines renders the log newest first as plain text, for the view and
// for copy.
func (m Model) activityLines() []string {
	lines := make([]string, 0, len(m.activityLog))
	for i := len(m.activityLog) - 1; i >= 0; i-- {
		e := m.activityLog[i]
		lines = append(lines, fmt.Sprintf("%s  %-18s  %s", e.Time.Format("15:04:05"), e.Action, e.Name))
	}
	return lines
}

func (m Model) handleActivityKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	last := max(0, len(m.activityLog)-1)
	switch msg.String() {
	case "esc", "q", "E":
		m.overlay = overlayNone
	case "j", "down":
		m.activityScroll = clamp(m.activityScroll+1, 0, last)
	case "k", "up":
		m.activityScroll = clamp(m.activityScroll-1, 0, last)
	case "pgdown", "ctrl+d":
		m.activityScroll = clamp(m.activityScroll+10, 0, last)
	case "pgup", "ctrl+u":
		m.activityScroll = clamp(m.activityScroll-10, 0, last)
	case "g", "home":
		m.activityScroll = 0
	case "G", "end":
		m.activityScroll = last
	case "c":
		lines := m.activityLines()
		if len(lines) == 0 {
			m.status, m.statusErr = "no activity to copy", true
			return m, nil
		}
		m.status, m.statusErr = fmt.Sprintf("copied %d activity line(s)", len(lines)), false
		return m, copyTextCmd(strings.Join(lines, "\n"))
	}
	return m, nil
}

// activityActionColor tints the action word: green for things coming up, red
// for things going wrong, yellow for deliberate stops and removals.
func activityActionColor(action string) lipgloss.Color {
	switch {
	case action == "start", action == "unpause", strings.HasPrefix(action, "health_status: healthy"), action == "create":
		return activePalette.OK
	case action == "die", action == "kill", action == "oom", strings.Contains(action, "unhealthy"):
		return activePalette.Bad
	case action == "stop", action == "pause", action == "restart", action == "destroy", action == "rename":
		return activePalette.Warn
	}
	return activePalette.Muted
}

func (m Model) activityOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(100, max(50, m.width-8))
	contentWidth := width - 4
	var lines []string
	if len(m.activityLog) == 0 {
		lines = append(lines, renderer.Styles.DetailMeta.Width(contentWidth).Render(
			"Nothing yet. Container events (start, stop, die, restart, health changes…) appear here as they happen while WhatTheDock is open."))
	} else {
		budget := max(3, m.softOverlayBodyBudget()-2)
		start, end := visibleRange(len(m.activityLog), m.activityScroll, budget)
		for i := start; i < end; i++ {
			e := m.activityLog[len(m.activityLog)-1-i]
			action := lipgloss.NewStyle().Foreground(activityActionColor(e.Action)).Bold(true).Render(fmt.Sprintf("%-18s", ansi.Truncate(e.Action, 18, "…")))
			row := e.Time.Format("15:04:05") + "  " + action + "  " + ansi.Truncate(e.Name, max(1, contentWidth-30), "…")
			if i == m.activityScroll {
				row = "› " + row
			} else {
				row = "  " + row
			}
			lines = append(lines, row)
		}
		lines = append(lines, renderer.Styles.DetailMeta.Render(fmt.Sprintf("events %d-%d of %d (newest first)", start+1, end, len(m.activityLog))))
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "j/k", Label: "scroll"},
		tideui.SoftHint{Key: "c", Label: "copy"},
		tideui.SoftHint{Key: "esc", Label: "close"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "docker activity · " + m.provider.Host().Name, Content: content, Width: width})
	return &overlay
}
