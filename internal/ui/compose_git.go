package ui

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// isGitURL reports whether s looks like a git repository URL (not a local
// path): any "://" scheme (https, ssh, git, git+ssh) or SCP-style git@host.
func isGitURL(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "git@") || strings.Contains(s, "://")
}

// cloneGitRepoShallow clones url into a fresh temp directory (depth 1, so it
// stays fast for large repos) and returns that directory. The caller owns
// removing it.
func cloneGitRepoShallow(ctx context.Context, url string) (string, error) {
	dir, err := os.MkdirTemp("", "whatthedock-git-")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1", url, dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		os.RemoveAll(dir)
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git clone %s: %s", url, msg)
	}
	return dir, nil
}

// isComposeFileName reports whether a file's base name is a Compose file.
func isComposeFileName(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
		return true
	}
	return strings.Contains(name, "compose") && (strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml"))
}

// findComposeFiles walks dir and returns the relative paths of every Compose
// file, skipping .git. Sorted by path.
func findComposeFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !isComposeFileName(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			rel = p
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func (m Model) cloneComposeGitRepoCmd(url string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		dir, err := cloneGitRepoShallow(ctx, url)
		if err != nil {
			return composeGitCloneMsg{err: err}
		}
		files, err := findComposeFiles(dir)
		if err != nil {
			os.RemoveAll(dir)
			return composeGitCloneMsg{err: err}
		}
		return composeGitCloneMsg{dir: dir, files: files}
	}
}

// importGitComposeFileCmd reads one cloned Compose file locally (never via the
// remote system — the clone lives on the machine running whatthedock) and
// imports it into the Compose catalog, removing the temp clone afterwards.
func (m Model) importGitComposeFileCmd(dir, source string) tea.Cmd {
	catalogDir := m.catalogDir
	return func() tea.Msg {
		defer os.RemoveAll(dir)
		content, err := os.ReadFile(filepath.Join(dir, source))
		if err != nil {
			return composeCatalogImportMsg{err: err}
		}
		if err := lintComposeYAML(string(content)); err != nil {
			return composeCatalogImportMsg{err: err}
		}
		entry, err := createComposeCatalogDraft(catalogDir, composeCatalogImportName(source), source, composeCatalogFileName(source, 0), string(content))
		return composeCatalogImportMsg{entry: entry, err: err}
	}
}

func (m *Model) discardComposeGitClone() {
	if m.composeGitDir != "" {
		os.RemoveAll(m.composeGitDir)
	}
	m.composeGitDir = ""
	m.composeGitFiles = nil
	m.composeGitCursor = 0
}

func (m Model) handleComposeCuratorGitKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.discardComposeGitClone()
		m.composeCuratorMode = composeCuratorList
	case "enter":
		url := strings.TrimSpace(m.composeCuratorEdit)
		if url == "" {
			m.composeCuratorErr = "git repository URL is required"
			return m, nil
		}
		if !isGitURL(url) {
			m.composeCuratorErr = "not a git repository URL — use https://, ssh://, or git@host:path"
			return m, nil
		}
		m.composeCuratorMessage = "cloning " + url + "..."
		m.composeCuratorErr = ""
		return m, m.cloneComposeGitRepoCmd(url)
	case "left":
		m.composeCuratorEditCursor = max(0, m.composeCuratorEditCursor-1)
	case "right":
		m.composeCuratorEditCursor = min(len([]rune(m.composeCuratorEdit)), m.composeCuratorEditCursor+1)
	case "home", "ctrl+a":
		m.composeCuratorEditCursor = 0
	case "end", "ctrl+e":
		m.composeCuratorEditCursor = len([]rune(m.composeCuratorEdit))
	case "backspace":
		m.editComposeCuratorText(-1)
	case "delete":
		m.editComposeCuratorText(1)
	case "ctrl+u":
		m.composeCuratorEdit = ""
		m.composeCuratorEditCursor = 0
	default:
		if len(msg.Runes) > 0 {
			m.insertComposeCuratorText(string(msg.Runes))
		}
	}
	return m, nil
}

func (m Model) handleComposeCuratorGitPickKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.discardComposeGitClone()
		m.composeCuratorMode = composeCuratorGit
		m.composeCuratorMessage = ""
		m.composeCuratorErr = ""
	case "j", "down":
		m.composeGitCursor = clamp(m.composeGitCursor+1, 0, max(0, len(m.composeGitFiles)-1))
	case "k", "up":
		m.composeGitCursor = clamp(m.composeGitCursor-1, 0, max(0, len(m.composeGitFiles)-1))
	case "enter":
		if len(m.composeGitFiles) == 0 {
			return m, nil
		}
		file := m.composeGitFiles[m.composeGitCursor]
		m.composeCuratorMode = composeCuratorList
		m.composeCuratorMessage = "adding " + file + "..."
		m.composeCuratorErr = ""
		return m, m.importGitComposeFileCmd(m.composeGitDir, file)
	}
	return m, nil
}

func (m Model) handleComposeGitCloneMsg(msg composeGitCloneMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.composeCuratorErr = msg.err.Error()
		m.composeCuratorMode = composeCuratorList
		return m, nil
	}
	if len(msg.files) == 0 {
		os.RemoveAll(msg.dir)
		m.composeCuratorErr = "no compose file found in that repository"
		m.composeCuratorMode = composeCuratorList
		return m, nil
	}
	m.composeGitDir = msg.dir
	m.composeGitFiles = msg.files
	m.composeGitCursor = 0
	m.composeCuratorMode = composeCuratorGitPick
	m.composeCuratorMessage = ""
	return m, nil
}

func (m Model) composeGitPromptLines(renderer tideui.Renderer, width int) []string {
	label := "Git repository URL"
	lines := []string{"", label + ": " + textWithCaret(m.composeCuratorEdit, m.composeCuratorEditCursor, width-lipgloss.Width(label)-2)}
	lines = append(lines, "", renderer.RenderSoftHints(width,
		tideui.SoftHint{Key: "enter", Label: "clone and import"},
		tideui.SoftHint{Key: "esc", Label: "cancel"},
	))
	return lines
}

func (m Model) composeGitPickLines(renderer tideui.Renderer, width int) []string {
	lines := []string{"", "Compose files in repository:"}
	if len(m.composeGitFiles) == 0 {
		return append(lines, "No compose file found.")
	}
	lines = append(lines, "")
	start, end := visibleRange(len(m.composeGitFiles), m.composeGitCursor, max(1, m.height-12))
	for i := start; i < end; i++ {
		lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
			Text:     m.composeGitFiles[i],
			Selected: i == m.composeGitCursor,
		}, width))
	}
	lines = append(lines, "", renderer.RenderSoftHints(width,
		tideui.SoftHint{Key: "enter", Label: "import"},
		tideui.SoftHint{Key: "↑/↓", Label: "choose"},
		tideui.SoftHint{Key: "esc", Label: "back"},
	))
	return lines
}
