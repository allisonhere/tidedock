package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/catalog"
)

// gitRepo creates a real local repository with the given files committed and
// returns its file:// URL plus a commit function for later changes.
func gitRepo(t *testing.T, files map[string]string) (url string, commit func(files map[string]string, remove ...string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(files map[string]string, remove ...string) {
		for name, content := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range remove {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		run("add", "-A")
		run("commit", "-q", "-m", "change")
	}
	run("init", "-q")
	write(files)
	return "file://" + dir, write
}

const composeV1 = "services:\n  web:\n    image: nginx:1.24\n"
const composeV2 = "services:\n  web:\n    image: nginx:1.25\n"

// importedEntry runs the real clone -> pick -> import flow against url and
// returns a model with the new entry highlighted in the catalog tab.
func importedEntry(t *testing.T, url, file string) (Model, catalog.Entry) {
	t.Helper()
	m := testModel()
	m.catalogDir = t.TempDir()

	cloned := runCmd(t, m.cloneComposeGitRepoCmd(url)).(composeGitCloneMsg)
	if cloned.err != nil {
		t.Fatalf("clone: %v", cloned.err)
	}
	updated, _ := m.handleComposeGitCloneMsg(cloned)
	m = updated.(Model)
	for i, f := range m.composeGitFiles {
		if f == file {
			m.composeGitCursor = i
		}
	}
	updated, cmd := m.handleComposeCuratorGitPickKey(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	imported := runCmd(t, cmd).(composeCatalogImportMsg)
	if imported.err != nil {
		t.Fatalf("import: %v", imported.err)
	}
	m.reloadComposeCuration()
	m.composeCuratorTab = composeCuratorCatalog
	m.composeCuratorStatus = composeStatusAll
	m.selectComposeCatalogEntry(imported.entry.ID)
	return m, imported.entry
}

func TestImportFromGitRemembersTheSource(t *testing.T) {
	url, _ := gitRepo(t, map[string]string{"deploy/compose.yml": composeV1, "README.md": "hi"})
	_, entry := importedEntry(t, url, "deploy/compose.yml")
	if entry.GitURL != url || entry.GitFile != "deploy/compose.yml" {
		t.Fatalf("entry git source = %q %q, want %q deploy/compose.yml", entry.GitURL, entry.GitFile, url)
	}
}

func TestGitUpdateReportsUpToDateThenOffersADiffAndApplies(t *testing.T) {
	url, commit := gitRepo(t, map[string]string{"compose.yml": composeV1})
	m, entry := importedEntry(t, url, "compose.yml")

	// Nothing changed upstream.
	updated, cmd := m.startComposeGitUpdate()
	m = updated.(Model)
	updated, _ = m.handleComposeGitUpdateMsg(runCmd(t, cmd).(composeGitUpdateMsg))
	m = updated.(Model)
	if m.composeCuratorMode == composeCuratorGitUpdate || !strings.Contains(m.composeCuratorMessage, "already up to date") {
		t.Fatalf("mode=%v message=%q, want an up-to-date message and no confirm", m.composeCuratorMode, m.composeCuratorMessage)
	}

	// Upstream changes.
	commit(map[string]string{"compose.yml": composeV2})
	updated, cmd = m.startComposeGitUpdate()
	m = updated.(Model)
	updated, _ = m.handleComposeGitUpdateMsg(runCmd(t, cmd).(composeGitUpdateMsg))
	m = updated.(Model)
	if m.composeCuratorMode != composeCuratorGitUpdate {
		t.Fatalf("mode = %v, want the confirm screen (err=%q)", m.composeCuratorMode, m.composeCuratorErr)
	}
	joined := strings.Join(m.composeGitUpdate.diff, "\n")
	if !strings.Contains(joined, "- ") || !strings.Contains(joined, "nginx:1.24") || !strings.Contains(joined, "nginx:1.25") {
		t.Fatalf("diff = %q, want the removed 1.24 and added 1.25 lines", joined)
	}

	// Cancel leaves the stored file alone.
	cancelled, _ := m.handleComposeCuratorGitUpdateKey(tea.KeyMsg{Type: tea.KeyEsc})
	if got, _ := catalog.Read(m.catalogDir, entry.ID); !strings.Contains(got, "nginx:1.24") {
		t.Fatalf("stored file changed on cancel:\n%s", got)
	}
	if cancelled.(Model).composeCuratorMode != composeCuratorList {
		t.Fatal("esc did not leave the confirm screen")
	}

	// Apply writes the new content.
	applied, _ := m.handleComposeCuratorGitUpdateKey(keyRunes("y"))
	got, err := catalog.Read(m.catalogDir, entry.ID)
	if err != nil || !strings.Contains(got, "nginx:1.25") || strings.Contains(got, "nginx:1.24") {
		t.Fatalf("stored file after apply = %q (%v), want the 1.25 version", got, err)
	}
	am := applied.(Model)
	if am.composeCuratorErr != "" || !strings.Contains(am.composeCuratorMessage, "updated") {
		t.Fatalf("err=%q message=%q, want an updated message", am.composeCuratorErr, am.composeCuratorMessage)
	}
}

func TestGitUpdateKeepsTheNoteAndStillSeesNoChange(t *testing.T) {
	url, _ := gitRepo(t, map[string]string{"compose.yml": composeV1})
	m, entry := importedEntry(t, url, "compose.yml")
	if err := catalog.UpdateNote(m.catalogDir, entry.ID, "my note"); err != nil {
		t.Fatal(err)
	}
	m.reloadComposeCuration()
	m.selectComposeCatalogEntry(entry.ID)

	updated, cmd := m.startComposeGitUpdate()
	updated, _ = updated.(Model).handleComposeGitUpdateMsg(runCmd(t, cmd).(composeGitUpdateMsg))
	if got := updated.(Model); got.composeCuratorMode == composeCuratorGitUpdate {
		t.Fatalf("a note header made an unchanged file look modified; diff:\n%s", strings.Join(got.composeGitUpdate.diff, "\n"))
	}
}

func TestGitUpdateRefusesEntriesWithoutAGitSource(t *testing.T) {
	m := testModel()
	m.catalogDir = t.TempDir()
	entry, err := catalog.Save(m.catalogDir, "plain", composeV1)
	if err != nil {
		t.Fatal(err)
	}
	m.reloadComposeCuration()
	m.composeCuratorTab = composeCuratorCatalog
	m.composeCuratorStatus = composeStatusAll
	m.selectComposeCatalogEntry(entry.ID)
	updated, cmd := m.startComposeGitUpdate()
	if cmd != nil || !strings.Contains(updated.(Model).composeCuratorErr, "wasn't imported from Git") {
		t.Fatalf("cmd=%v err=%q, want a refusal and no clone", cmd != nil, updated.(Model).composeCuratorErr)
	}
}

func TestGitUpdateReportsAFileRemovedUpstream(t *testing.T) {
	url, commit := gitRepo(t, map[string]string{"compose.yml": composeV1, "other.yml": "x: 1\n"})
	m, _ := importedEntry(t, url, "compose.yml")
	commit(nil, "compose.yml")

	updated, cmd := m.startComposeGitUpdate()
	updated, _ = updated.(Model).handleComposeGitUpdateMsg(runCmd(t, cmd).(composeGitUpdateMsg))
	if got := updated.(Model); !strings.Contains(got.composeCuratorErr, "no longer in") || got.composeCuratorMode == composeCuratorGitUpdate {
		t.Fatalf("err=%q mode=%v, want a 'no longer in' error", got.composeCuratorErr, got.composeCuratorMode)
	}
}

func TestGitUpdateRejectsAnEscapingRecordedPath(t *testing.T) {
	msg := runCmd(t, gitUpdateCheckCmd(catalog.Entry{ID: "x", Name: "x", GitURL: "file:///nonexistent", GitFile: "../../etc/passwd"})).(composeGitUpdateMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "unsafe file path") {
		t.Fatalf("err = %v, want an unsafe-path refusal before any clone", msg.err)
	}
}
