package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
)

// imagePullStage tracks the image curator's pull sub-flow: type a reference,
// optionally browse its tags, then pull.
type imagePullStage int

const (
	imagePullNone imagePullStage = iota
	imagePullPrompt
	imagePullTags
	imagePullPulling
)

// imageRefHasTag reports whether ref already names a concrete image
// (repository:tag or repository@digest) rather than a bare repository.
func imageRefHasTag(ref string) bool {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	return strings.Contains(ref, ":") || strings.Contains(ref, "@")
}

func (m Model) listImageTagsCmd(ref string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tags, err := (registry.Client{}).ListTags(ctx, ref)
		return imageTagsMsg{ref: ref, tags: tags, err: err}
	}
}

func (m Model) pullImageCmd(ref string) tea.Cmd {
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		return imagePullDoneMsg{ref: ref, err: provider.PullImage(ctx, ref, func(app.PullProgress) {})}
	}
}

func (m Model) openImageCuration() (tea.Model, tea.Cmd) {
	m.overlay = overlayImageCuration
	m.imageCursor = 0
	m.imageSelected = map[string]bool{}
	m.imageLoading = true
	m.imageConfirming = false
	m.imageRemoving = false
	m.imageError = ""
	m.imageResult = ""
	m.imagePullStage = imagePullNone
	m.imagePullDraft = ""
	m.imagePullRef = ""
	m.imagePullTarget = ""
	m.imagePullTags = nil
	m.imagePullCursor = 0
	m.imagePullErr = ""
	return m, m.loadImagesCmd()
}

func (m Model) loadImagesCmd() tea.Cmd {
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		images, err := provider.Images(ctx)
		return imageListMsg{images: images, err: err}
	}
}

func (m Model) selectedImageCount() int {
	count := 0
	for _, image := range m.imageItems {
		if image.Removable() && m.imageSelected[image.ID.ID] {
			count++
		}
	}
	return count
}

func (m Model) selectedImageBytes() int64 {
	var total int64
	for _, image := range m.imageItems {
		if image.Removable() && m.imageSelected[image.ID.ID] {
			total += maxInt64(0, image.Size)
		}
	}
	return total
}

func (m Model) removableImages() []domain.Image {
	images := make([]domain.Image, 0, len(m.imageItems))
	for _, image := range m.imageItems {
		if image.Removable() {
			images = append(images, image)
		}
	}
	return images
}

func (m Model) selectedImageRefs() []string {
	refs := make([]string, 0, m.selectedImageCount())
	for _, image := range m.imageItems {
		if image.Removable() && m.imageSelected[image.ID.ID] {
			refs = append(refs, image.ID.ID)
		}
	}
	return refs
}

func (m Model) removeImagesCmd(refs []string) tea.Cmd {
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result := imageRemoveDoneMsg{}
		for _, ref := range refs {
			if err := provider.RemoveImage(ctx, ref); err != nil {
				result.failures = append(result.failures, shortImageRef(ref)+": "+friendlyDockerError(err))
				continue
			}
			result.removed = append(result.removed, ref)
		}
		return result
	}
}

func (m Model) handleImageCurationKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.imageLoading {
		if msg.String() == "esc" {
			m.overlay = overlayNone
		}
		return m, nil
	}
	if m.imageRemoving {
		return m, nil
	}
	if m.imagePullStage != imagePullNone {
		switch m.imagePullStage {
		case imagePullPrompt:
			switch msg.String() {
			case "esc":
				m.imagePullStage = imagePullNone
				m.imagePullDraft = ""
				m.imagePullErr = ""
			case "enter":
				ref := strings.TrimSpace(m.imagePullDraft)
				if ref == "" {
					m.imagePullErr = "image reference is required"
					return m, nil
				}
				if imageRefHasTag(ref) {
					m.imagePullStage = imagePullPulling
					m.imagePullTarget = ref
					m.imagePullErr = ""
					return m, m.pullImageCmd(ref)
				}
				m.imagePullRef = ref
				m.imagePullStage = imagePullTags
				m.imagePullErr = ""
				m.imagePullTags = nil
				m.imagePullCursor = 0
				return m, m.listImageTagsCmd(ref)
			case "backspace":
				m.imagePullDraft = dropLastRune(m.imagePullDraft)
			case "ctrl+u":
				m.imagePullDraft = ""
			default:
				if len(msg.Runes) > 0 {
					m.imagePullDraft += string(msg.Runes)
				}
			}
		case imagePullTags:
			switch msg.String() {
			case "esc":
				m.imagePullStage = imagePullPrompt
				m.imagePullErr = ""
			case "j", "down":
				m.imagePullCursor = clamp(m.imagePullCursor+1, 0, max(0, len(m.imagePullTags)-1))
			case "k", "up":
				m.imagePullCursor = clamp(m.imagePullCursor-1, 0, max(0, len(m.imagePullTags)-1))
			case "enter":
				if len(m.imagePullTags) == 0 {
					return m, nil
				}
				target := m.imagePullRef + ":" + m.imagePullTags[m.imagePullCursor]
				m.imagePullStage = imagePullPulling
				m.imagePullTarget = target
				m.imagePullErr = ""
				return m, m.pullImageCmd(target)
			}
		case imagePullPulling:
			// Block input while the pull is in flight.
		}
		return m, nil
	}
	if m.imageConfirming {
		switch msg.String() {
		case "esc", "n":
			m.imageConfirming = false
		case "y", "enter":
			refs := m.selectedImageRefs()
			if len(refs) == 0 {
				m.imageConfirming = false
				return m, nil
			}
			m.imageRemoving = true
			return m, m.removeImagesCmd(refs)
		}
		return m, nil
	}
	switch msg.String() {
	case "esc", "q":
		m.overlay = overlayNone
	case "j", "down":
		m.imageCursor = clamp(m.imageCursor+1, 0, max(0, len(m.imageItems)-1))
	case "k", "up":
		m.imageCursor = clamp(m.imageCursor-1, 0, max(0, len(m.imageItems)-1))
	case "r":
		m.imageLoading = true
		m.imageError = ""
		return m, m.loadImagesCmd()
	case "p":
		m.imagePullStage = imagePullPrompt
		m.imagePullDraft = ""
		m.imagePullRef = ""
		m.imagePullTarget = ""
		m.imagePullTags = nil
		m.imagePullCursor = 0
		m.imagePullErr = ""
	case " ", "space":
		if len(m.imageItems) > 0 {
			image := m.imageItems[m.imageCursor]
			if image.Removable() {
				m.imageSelected[image.ID.ID] = !m.imageSelected[image.ID.ID]
				m.imageCursor = clamp(m.imageCursor+1, 0, max(0, len(m.imageItems)-1))
			}
		}
	case "enter":
		if len(m.imageItems) == 0 {
			return m, nil
		}
		ref := runnableImageRef(m.imageItems[m.imageCursor])
		if ref == "" {
			m.imageError = "this image has no tag, so there is nothing to run it by; pull or tag it first"
			return m, nil
		}
		draft := m.defaultCreateDraft()
		draft.Mode = createModeStandalone
		draft.Image = ref
		draft.ContainerName = containerNameForImage(ref)
		draft.Service = draft.ContainerName
		m.openCreateOverlayWithDraft(draft)
		return m, nil
	case "d":
		if m.selectedImageCount() > 0 {
			m.imageConfirming = true
		}
	}
	return m, nil
}

func (m Model) imageCurationOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(106, max(58, m.width-8))
	contentWidth := width - 4
	if m.imageLoading {
		content := renderer.RenderSoftBody(width, "Loading images…\n\n"+renderer.RenderSoftHints(contentWidth, tideui.SoftHint{Key: "esc", Label: "cancel"}))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "image curator · " + m.provider.Host().Name, Content: content, Width: width})
		return &overlay
	}
	if m.imagePullStage == imagePullPrompt {
		lines := []string{renderer.Styles.DetailMeta.Width(contentWidth).Render("Pull an image — a bare repository (e.g. nginx) lists its tags, or give repository:tag:")}
		lines = append(lines, "", renderer.Styles.InputFocused.Width(max(20, contentWidth-4)).Render(m.imagePullDraft))
		feedback := ""
		if m.imagePullErr != "" {
			feedback = "error: " + m.imagePullErr
		}
		lines = append(lines, "", ansi.Truncate(feedback, max(1, contentWidth), "…"), "",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "enter", Label: "pull"},
				tideui.SoftHint{Key: "esc", Label: "cancel"},
			))
		content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "pull image · " + m.provider.Host().Name, Content: content, Width: width})
		return &overlay
	}
	if m.imagePullStage == imagePullTags {
		lines := []string{renderer.Styles.DetailMeta.Width(contentWidth).Render("Tags for " + m.imagePullRef + ":")}
		if len(m.imagePullTags) == 0 {
			lines = append(lines, "", "No tags found.")
		} else {
			lines = append(lines, "")
			start, end := visibleRange(len(m.imagePullTags), m.imagePullCursor, max(1, m.height-10))
			for i := start; i < end; i++ {
				lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
					Text:     m.imagePullTags[i],
					Selected: i == m.imagePullCursor,
				}, contentWidth))
			}
		}
		lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter", Label: "pull tag"},
			tideui.SoftHint{Key: "↑/↓", Label: "choose"},
			tideui.SoftHint{Key: "esc", Label: "back"},
		))
		content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "pull image · " + m.provider.Host().Name, Content: content, Width: width})
		return &overlay
	}
	if m.imagePullStage == imagePullPulling {
		content := renderer.RenderSoftBody(width, "Pulling "+m.imagePullTarget+"…\n\nThis can take a while for large images.")
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "pulling image · " + m.provider.Host().Name, Content: content, Width: width})
		return &overlay
	}
	lines := []string{m.imageCommandStrip(renderer, contentWidth)}
	if len(m.imageItems) == 0 {
		lines = append(lines, "", "No images found on this Docker host.")
	} else {
		lines = append(lines, "", imageTableHeader(contentWidth))
		start, end := visibleRange(len(m.imageItems), m.imageCursor, max(1, m.height-13))
		for i := start; i < end; i++ {
			image := m.imageItems[i]
			marker := " "
			if i == m.imageCursor {
				marker = ">"
			}
			selected := " "
			if m.imageSelected[image.ID.ID] {
				selected = "x"
			}
			lines = append(lines, imageTableRow(renderer, contentWidth, i, marker, i == m.imageCursor, selected, image))
		}
		lines = append(lines, fmt.Sprintf("rows %d-%d of %d", start+1, end, len(m.imageItems)))
	}
	// Keep this summary row present even with no selection so choosing the
	// first image cannot change the modal height or move the table upward.
	lines = append(lines, "", fmt.Sprintf("selected: %d image(s), %s reclaimable", m.selectedImageCount(), formatBytes(uint64(m.selectedImageBytes()))))
	feedback := m.imageResult
	if m.imageError != "" {
		feedback = "error: " + m.imageError
	}
	// Reserve one feedback row up front. Completion and failure messages stay
	// on that row so the modal never grows when deletion reports back.
	lines = append(lines, "", ansi.Truncate(feedback, max(1, contentWidth), "…"))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "image curator · " + m.provider.Host().Name, Content: content, Width: width})
	return &overlay
}

func (m Model) imageCommandStrip(renderer tideui.Renderer, width int) string {
	text := "enter run   p pull   space select   d delete   r refresh   esc close"
	fg := renderer.Styles.Theme.Fg
	bg := renderer.Styles.Theme.StatusBar
	bold := false
	switch {
	case m.imageRemoving:
		text = "REMOVING SELECTED IMAGES..."
		fg, bg = emphasisColors(renderer, activePalette.Info)
		bold = true
	case m.imageConfirming:
		text = fmt.Sprintf("DELETE %d IMAGE(S)?   y/enter continue   n/esc cancel", m.selectedImageCount())
		fg, bg = emphasisColors(renderer, activePalette.Bad)
		bold = true
	case m.selectedImageCount() > 0:
		text = fmt.Sprintf("%d IMAGE(S) SELECTED · %s RECLAIMABLE   d DELETE", m.selectedImageCount(), formatBytes(uint64(m.selectedImageBytes())))
		fg, bg = emphasisColors(renderer, activePalette.Warn)
		bold = true
	}
	text = ansi.Truncate(" "+text, max(1, width), "…")
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Bold(bold).Width(width).Render(text)
}

// runnableImageRef is the reference a container for image is created from:
// its first tag, which is what a person would type. An untagged image (only
// <none>:<none>, or a bare digest) has no such name.
func runnableImageRef(image domain.Image) string {
	for _, tag := range image.RepoTags {
		if tag != "" && !strings.HasPrefix(tag, "<none>") {
			return tag
		}
	}
	return ""
}

// containerNameForImage suggests a container name from an image reference:
// its last path segment without the tag or digest, so
// "codeberg.org/forgejo/forgejo:17.0.2" suggests "forgejo".
func containerNameForImage(ref string) string {
	name := ref
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.Index(name, ":"); i >= 0 {
		name = name[:i]
	}
	name = strings.Trim(name, "-_.")
	if name == "" {
		return "new-container"
	}
	return name
}

func shortImageRef(ref string) string {
	ref = strings.TrimPrefix(ref, "sha256:")
	if len(ref) > 12 {
		return ref[:12]
	}
	return ref
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func sortImages(images []domain.Image) {
	sort.Slice(images, func(i, j int) bool { return images[i].DisplayName() < images[j].DisplayName() })
}

func imageTableHeader(width int) string {
	nameWidth, sizeWidth, stateWidth, idWidth := imageColumnWidths(width)
	return imageTableCell("", 1) + " " + imageTableCell("", 3) + " " +
		imageTableCell("IMAGE", nameWidth) + "  " + imageTableCell("SIZE", sizeWidth) + "  " +
		imageTableCell("STATE", stateWidth) + "  " + imageTableCell("ID", idWidth)
}

func imageTableRow(renderer tideui.Renderer, width, index int, marker string, highlighted bool, selected string, image domain.Image) string {
	nameWidth, sizeWidth, stateWidth, idWidth := imageColumnWidths(width)
	state := "USED"
	stateColor := lipgloss.Color(activePalette.OK)
	if image.Removable() {
		state = "UNUSED"
		stateColor = lipgloss.Color(activePalette.Bad)
	}
	rowBG := stripedRowBackground(renderer, index%2 == 1, highlighted)
	base := lipgloss.NewStyle().Background(rowBG).Foreground(styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg))
	stateCell := base.Foreground(stateColor).Bold(true).Render(imageTableCell(state, stateWidth))
	row := base.Render(imageTableCell(marker, 1)) + base.Render(" ") + base.Render(imageTableCell("["+selected+"]", 3)) + base.Render(" ") +
		base.Render(imageTableCell(image.DisplayName(), nameWidth)) + base.Render("  ") +
		base.Render(imageTableCell(formatBytes(uint64(maxInt64(0, image.Size))), sizeWidth)) + base.Render("  ") +
		stateCell + base.Render("  ") + base.Render(imageTableCell(image.ShortID(), idWidth))
	return lipgloss.NewStyle().Background(rowBG).Width(width).Render(row)
}

func imageColumnWidths(width int) (name, size, state, id int) {
	size, state, id = 8, 6, 12
	name = max(18, width-1-1-3-3-2-2-size-state-id)
	return name, size, state, id
}

func imageTableCell(value string, width int) string {
	value = ansi.Truncate(value, width, "…")
	if gap := width - lipgloss.Width(value); gap > 0 {
		value += strings.Repeat(" ", gap)
	}
	return value
}
