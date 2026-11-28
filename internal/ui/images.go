package ui

import (
	"context"
	"errors"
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
	imagePullLogin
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
	client := registry.Client{Login: m.registryLogin}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tags, err := client.ListTags(ctx, ref)
		return imageTagsMsg{ref: ref, tags: tags, err: err}
	}
}

// startImagePull switches the curator to the pulling stage and returns the
// command that pulls ref. Per-layer progress is pushed through the shared
// actionProgress channel (drained on every status tick), so the pulling
// screen shows live layer status instead of a static message.
func (m *Model) startImagePull(ref string) tea.Cmd {
	provider := m.provider
	progress := make(chan string, 16)
	m.imagePullStage = imagePullPulling
	m.imagePullTarget = ref
	m.imagePullErr = ""
	m.actionProgress = progress
	m.actionProgressText = "pulling " + ref + "…"
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		onProgress := func(p app.PullProgress) { sendActionProgress(progress, formatPullProgress(ref, p)) }
		return imagePullDoneMsg{ref: ref, err: provider.PullImage(ctx, ref, onProgress)}
	}
}

// openImagePullLogin switches to the registry login screen for the registry
// named by the reference typed at the pull prompt, prefilling the username of
// any login already saved for it.
func (m *Model) openImagePullLogin() {
	ref := strings.TrimSpace(m.imagePullDraft)
	if ref == "" {
		m.imagePullErr = "type an image reference first, so the login is saved for the right registry"
		return
	}
	host, _ := registry.SplitRef(ref)
	m.imagePullLoginHost = registry.LoginHost(host)
	m.imagePullLoginUser, m.imagePullLoginPass = "", ""
	if m.registryLogin != nil {
		if user, _, ok := m.registryLogin(m.imagePullLoginHost); ok {
			m.imagePullLoginUser = user
		}
	}
	m.imagePullLoginField = 0
	m.imagePullStage = imagePullLogin
	m.imagePullErr, m.imagePullNote = "", ""
}

// saveImagePullLogin stores (or, with both fields empty, removes) the login
// for the registry host and returns to the pull prompt. A failure keeps the
// login screen open with the error.
func (m *Model) saveImagePullLogin() {
	host, user, pass := m.imagePullLoginHost, strings.TrimSpace(m.imagePullLoginUser), m.imagePullLoginPass
	var err error
	note := ""
	switch {
	case user == "" && pass == "":
		if m.forgetRegistryLogin != nil {
			err = m.forgetRegistryLogin(host)
		}
		note = "removed the saved login for " + host
	case user == "":
		m.imagePullErr = "username is required (leave both fields empty to remove the saved login)"
		return
	default:
		if m.storeRegistryLogin == nil {
			err = errors.New("no keychain available")
		} else {
			err = m.storeRegistryLogin(host, user, pass)
		}
		note = "saved login for " + host + " — press enter to continue"
	}
	if err != nil {
		m.imagePullErr = err.Error()
		return
	}
	m.imagePullLoginUser, m.imagePullLoginPass = "", ""
	m.imagePullStage = imagePullPrompt
	m.imagePullErr, m.imagePullNote = "", note
}

func (m Model) openImageCuration() (tea.Model, tea.Cmd) {
	m.overlay = overlayImageCuration
	m.imageDetailOpen = false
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
	m.imagePullNote = ""
	m.imagePullLoginUser, m.imagePullLoginPass = "", ""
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
	if m.imageDetailOpen {
		switch msg.String() {
		case "esc", "q", "i":
			m.imageDetailOpen = false
		case "j", "down":
			m.imageDetailScroll = clamp(m.imageDetailScroll+1, 0, max(0, len(m.imageDetailLayers)-1))
		case "k", "up":
			m.imageDetailScroll = clamp(m.imageDetailScroll-1, 0, max(0, len(m.imageDetailLayers)-1))
		}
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
					return m, m.startImagePull(ref)
				}
				m.imagePullRef = ref
				m.imagePullStage = imagePullTags
				m.imagePullErr = ""
				m.imagePullTags = nil
				m.imagePullCursor = 0
				return m, m.listImageTagsCmd(ref)
			case "ctrl+l":
				m.openImagePullLogin()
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
				return m, m.startImagePull(m.imagePullRef + ":" + m.imagePullTags[m.imagePullCursor])
			}
		case imagePullLogin:
			field := &m.imagePullLoginUser
			if m.imagePullLoginField == 1 {
				field = &m.imagePullLoginPass
			}
			switch msg.String() {
			case "esc":
				m.imagePullLoginUser, m.imagePullLoginPass = "", ""
				m.imagePullStage = imagePullPrompt
				m.imagePullErr = ""
			case "tab", "shift+tab", "up", "down":
				m.imagePullLoginField = 1 - m.imagePullLoginField
			case "enter":
				if m.imagePullLoginField == 0 {
					m.imagePullLoginField = 1
					return m, nil
				}
				m.saveImagePullLogin()
			case "backspace":
				*field = dropLastRune(*field)
			case "ctrl+u":
				*field = ""
			default:
				if len(msg.Runes) > 0 {
					*field += string(msg.Runes)
				}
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
		m.imagePullNote = ""
	case "i":
		if len(m.imageItems) == 0 {
			return m, nil
		}
		image := m.imageItems[m.imageCursor]
		m.imageDetailOpen, m.imageDetailLoading = true, true
		m.imageDetailImage, m.imageDetailRef = image, image.ID.ID
		m.imageDetailLayers, m.imageDetailScroll, m.imageDetailErr = nil, 0, ""
		return m, m.loadImageHistoryCmd(image.ID.ID)
	case "a":
		// Select (or, when everything unused is already selected, clear) every
		// image no container uses — with d, this is prune.
		all := true
		for _, image := range m.imageItems {
			if image.Removable() && !m.imageSelected[image.ID.ID] {
				all = false
			}
		}
		for _, image := range m.imageItems {
			if image.Removable() {
				m.imageSelected[image.ID.ID] = !all
			}
		}
	case " ", "space":
		if len(m.imageItems) > 0 {
			image := m.imageItems[m.imageCursor]
			if image.Removable() {
				m.imageSelected[image.ID.ID] = !m.imageSelected[image.ID.ID]
				m.imageCursor = clamp(m.imageCursor+1, 0, max(0, len(m.imageItems)-1))
			} else {
				m.imageError = ""
				m.imageResult = image.DisplayName() + " can't be selected: a container uses it"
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
	if m.imageDetailOpen {
		return m.imageDetailOverlay(renderer, width, contentWidth)
	}
	if m.imagePullStage == imagePullPrompt {
		lines := []string{renderer.Styles.DetailMeta.Width(contentWidth).Render("Pull an image — a bare repository (e.g. nginx) lists its tags, or give repository:tag:")}
		lines = append(lines, "", renderer.Styles.InputFocused.Width(max(20, contentWidth-4)).Render(m.imagePullDraft))
		feedback := ""
		switch {
		case m.imagePullErr != "":
			feedback = "error: " + m.imagePullErr
			if strings.Contains(m.imagePullErr, "authentication") || strings.Contains(m.imagePullErr, "rejected") {
				feedback += "  (ctrl+l: registry login)"
			}
		case m.imagePullNote != "":
			feedback = m.imagePullNote
		}
		lines = append(lines, "", ansi.Truncate(feedback, max(1, contentWidth), "…"), "",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "enter", Label: "pull"},
				tideui.SoftHint{Key: "ctrl+l", Label: "registry login"},
				tideui.SoftHint{Key: "esc", Label: "cancel"},
			))
		content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "pull image · " + m.provider.Host().Name, Content: content, Width: width})
		return &overlay
	}
	if m.imagePullStage == imagePullLogin {
		inputWidth := max(20, contentWidth-4)
		user := renderer.Styles.DetailMeta.Width(inputWidth).Render(m.imagePullLoginUser)
		pass := renderer.Styles.DetailMeta.Width(inputWidth).Render(strings.Repeat("•", len([]rune(m.imagePullLoginPass))))
		if m.imagePullLoginField == 0 {
			user = renderer.Styles.InputFocused.Width(inputWidth).Render(m.imagePullLoginUser)
		} else {
			pass = renderer.Styles.InputFocused.Width(inputWidth).Render(strings.Repeat("•", len([]rune(m.imagePullLoginPass))))
		}
		feedback := ""
		if m.imagePullErr != "" {
			feedback = "error: " + m.imagePullErr
		}
		lines := []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Saved in your OS keychain, used for tag listing and every pull from " + m.imagePullLoginHost + "."),
			"", "Username", user, "", "Password", pass, "",
			ansi.Truncate(feedback, max(1, contentWidth), "…"), "",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "enter", Label: "next / save"},
				tideui.SoftHint{Key: "tab", Label: "switch field"},
				tideui.SoftHint{Key: "esc", Label: "back"},
			),
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Both fields empty removes the saved login."),
		}
		content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "registry login · " + m.imagePullLoginHost, Content: content, Width: width})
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
		progress := ansi.Truncate(m.actionProgressText, max(1, contentWidth), "…")
		content := renderer.RenderSoftBody(width, "Pulling "+m.imagePullTarget+"…\n\n"+progress+"\n\nLarge images take a while; this closes when the pull finishes.")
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
	text := "enter run   i details   p pull   space select   a all unused   d delete   r refresh   esc close"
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

func (m Model) loadImageHistoryCmd(ref string) tea.Cmd {
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		layers, err := provider.ImageHistory(ctx, ref)
		return imageHistoryMsg{ref: ref, layers: layers, err: err}
	}
}

// layerCommand tidies a history entry's CreatedBy for display: Docker's
// "/bin/sh -c #(nop) CMD …" becomes "CMD …" and a bare "/bin/sh -c …" becomes
// "RUN …", with runs of whitespace collapsed.
func layerCommand(createdBy string) string {
	s := strings.TrimSpace(createdBy)
	switch {
	case strings.HasPrefix(s, "/bin/sh -c #(nop)"):
		s = strings.TrimSpace(strings.TrimPrefix(s, "/bin/sh -c #(nop)"))
	case strings.HasPrefix(s, "/bin/sh -c "):
		s = "RUN " + strings.TrimSpace(strings.TrimPrefix(s, "/bin/sh -c "))
	}
	return strings.Join(strings.Fields(s), " ")
}

// imageDetailOverlay shows one image's summary and its layer history.
func (m Model) imageDetailOverlay(renderer tideui.Renderer, width, contentWidth int) *tideui.Overlay {
	image := m.imageDetailImage
	meta := renderer.Styles.DetailMeta.Width(contentWidth)
	used := "not used by any container"
	if image.Containers > 0 {
		used = fmt.Sprintf("used by %d container(s)", image.Containers)
	}
	lines := []string{
		meta.Render("Image    " + ansi.Truncate(image.DisplayName(), max(1, contentWidth-9), "…")),
		meta.Render("ID       " + image.ShortID()),
		meta.Render("Size     " + formatBytes(uint64(maxInt64(0, image.Size))) + "   ·   " + used),
		meta.Render("Created  " + image.Created.Format("2006-01-02 15:04")),
		"",
	}
	switch {
	case m.imageDetailLoading:
		lines = append(lines, "Loading layer history…")
	case m.imageDetailErr != "":
		lines = append(lines, "error: "+ansi.Truncate(m.imageDetailErr, max(1, contentWidth-7), "…"))
	case len(m.imageDetailLayers) == 0:
		lines = append(lines, "No layer history recorded for this image.")
	default:
		lines = append(lines, imageTableCell("CREATED", 10)+"  "+imageTableCell("SIZE", 9)+"  "+imageTableCell("LAYER", max(8, contentWidth-23)))
		start, end := visibleRange(len(m.imageDetailLayers), m.imageDetailScroll, max(1, m.height-18))
		for i := start; i < end; i++ {
			layer := m.imageDetailLayers[i]
			size := "-"
			if layer.Size > 0 {
				size = formatBytes(uint64(layer.Size))
			}
			lines = append(lines, imageTableCell(layer.Created.Format("2006-01-02"), 10)+"  "+imageTableCell(size, 9)+"  "+
				imageTableCell(layerCommand(layer.CreatedBy), max(8, contentWidth-23)))
		}
		lines = append(lines, fmt.Sprintf("layers %d-%d of %d", start+1, end, len(m.imageDetailLayers)))
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "↑/↓", Label: "scroll"},
		tideui.SoftHint{Key: "esc/i", Label: "back"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "image details · " + m.provider.Host().Name, Content: content, Width: width})
	return &overlay
}
