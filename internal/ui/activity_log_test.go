package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/domain"
)

func ev(id, action, name string, at time.Time) domain.ContainerEvent {
	return domain.ContainerEvent{ID: domain.ResourceID{Host: "local", ID: id}, Action: action, Name: name, Time: at}
}

func TestContainerEventsAreRecordedNewestFirstWithoutExecNoise(t *testing.T) {
	m := testModel()
	t0 := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	for _, e := range []domain.ContainerEvent{
		ev("1", "start", "web", t0),
		ev("1", "exec_create: sh", "web", t0.Add(time.Second)),
		ev("1", "exec_start: sh", "web", t0.Add(time.Second)),
		ev("1", "die", "web", t0.Add(2*time.Second)),
	} {
		m, _ = feed(t, m, containerEventMsg{epoch: m.systemEpoch, event: e})

	}
	lines := m.activityLines()
	if len(lines) != 2 {
		t.Fatalf("lines = %q, want just start and die (exec_* skipped)", lines)
	}
	if !strings.Contains(lines[0], "die") || !strings.Contains(lines[1], "start") {
		t.Fatalf("lines = %q, want newest first", lines)
	}
	if !strings.HasPrefix(lines[0], "10:00:02") {
		t.Fatalf("first line = %q, want the event's own time, not now", lines[0])
	}
}

func TestEventsFromAnOldSystemEpochAreIgnored(t *testing.T) {
	m := testModel()
	m, _ = feed(t, m, containerEventMsg{epoch: m.systemEpoch + 1, event: ev("1", "start", "web", time.Now())})
	if len(m.activityLog) != 0 {
		t.Fatalf("a stale-epoch event was recorded: %v", m.activityLog)
	}
}

func TestActivityNameFallsBackToTheSnapshotThenTheShortID(t *testing.T) {
	m := testModel()
	m.recordActivity(ev("1", "start", "", time.Now())) // container 1 is in the snapshot
	m.recordActivity(ev("0123456789abcdef", "die", "", time.Now()))
	if !strings.Contains(m.activityLog[0].Name, "radarr") {
		t.Fatalf("name = %q, want the snapshot's name for container 1", m.activityLog[0].Name)
	}
	if m.activityLog[1].Name != "0123456789ab" {
		t.Fatalf("name = %q, want the 12-char short ID", m.activityLog[1].Name)
	}
}

func TestActivityLogIsCappedAtItsLimit(t *testing.T) {
	m := testModel()
	for i := range activityLogCap + 25 {
		m.recordActivity(ev("1", "start", fmt.Sprintf("c%d", i), time.Unix(int64(i), 0)))
	}
	if len(m.activityLog) != activityLogCap {
		t.Fatalf("len = %d, want %d", len(m.activityLog), activityLogCap)
	}
	if m.activityLog[0].Name != "c25" || m.activityLog[len(m.activityLog)-1].Name != fmt.Sprintf("c%d", activityLogCap+24) {
		t.Fatalf("kept %q..%q, want the newest %d", m.activityLog[0].Name, m.activityLog[len(m.activityLog)-1].Name, activityLogCap)
	}
}

func TestActivityOverlayOpensScrollsAndCloses(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 20 // short enough that 30 events cannot all fit
	for i := range 30 {
		m.recordActivity(ev("1", "restart", fmt.Sprintf("svc%02d", i), time.Unix(int64(1000+i), 0)))
	}
	m, _ = feed(t, m, keyRunes("E"))
	if m.overlay != overlayActivity {
		t.Fatalf("overlay = %v, want the activity log after E", m.overlay)
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "svc29") || strings.Contains(view, "svc00") {
		t.Fatalf("view should show the newest entries first and not the oldest:\n%s", view)
	}
	for range 29 {
		m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyDown})
	}
	if m.activityScroll != 29 {
		t.Fatalf("scroll = %d, want 29 (the oldest)", m.activityScroll)
	}
	if !strings.Contains(ansi.Strip(m.View()), "svc00") {
		t.Fatal("scrolling to the end should reveal the oldest entry")
	}
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay != overlayNone {
		t.Fatalf("overlay = %v after esc, want closed", m.overlay)
	}
}

func TestActivityOverlayWhenEmptyExplainsItself(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 40
	m, _ = feed(t, m, keyRunes("E"))
	if !strings.Contains(ansi.Strip(m.View()), "Nothing yet") {
		t.Fatalf("empty log view should say so:\n%s", ansi.Strip(m.View()))
	}
	m, cmd := feed(t, m, keyRunes("c"))
	if cmd != nil || !m.statusErr {
		t.Fatalf("copy with nothing logged: cmd=%v statusErr=%v, want an error status and no copy", cmd != nil, m.statusErr)
	}
}

func TestSwitchingSystemsClearsTheActivityLog(t *testing.T) {
	m := testModel()
	m.recordActivity(ev("1", "start", "web", time.Now()))
	m, _ = feed(t, m, systemSwitchMsg{provider: m.provider})
	if len(m.activityLog) != 0 {
		t.Fatalf("activity from the previous host survived a system switch: %v", m.activityLog)
	}
}
