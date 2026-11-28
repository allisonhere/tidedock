package ui

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	sp "github.com/allisonhere/cli-spinners"
	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	colorful "github.com/lucasb-eyer/go-colorful"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/systems"
)

func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	// Refresh the derived accent set before painting so container state, log
	// severity, graphs and the inspector track the active theme.
	setActivePalette(m.theme)
	renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: tideui.Compact, PaneCorners: tideui.RoundCorners, ModalShadow: m.settings.ModalShadow})
	topbar := m.renderTopbar(renderer)
	if m.height == 1 {
		return topbar
	}
	activityTitle, activityHint := m.activityHeader()
	inspectorTitle := "Inspector"
	if selected := m.selectedContainer(); selected != nil {
		inspectorTitle = "Inspector: " + containerTitle(*selected)
	}
	treeContent, inspectorContent := m.renderTree(renderer), m.renderInspector(renderer)
	if m.logsExpanded && !m.compactLayout() {
		// Skip the real (and, at sliver width, likely garbled) content
		// entirely — just an icon indicating each pane is collapsed, not
		// gone. See columnRatios' doc comment for why the width these
		// render against comes from the same source as the Layout call
		// below rather than a second guess at it.
		treeContent = renderCollapsedPane(renderer, m.leftPaneWidth(), m.paneContentRows(), "▸")
		inspectorContent = renderCollapsedPane(renderer, m.rightPaneWidth(), m.paneContentRows(), "◂")
	}
	panes := [3]tideui.Pane{
		{Title: "Containers", Hint: "tree", Content: treeContent, Focused: m.focus == paneTree},
		{Title: activityTitle, Hint: activityHint, Content: m.renderActivity(renderer), Focused: m.focus == paneActivity},
		{Title: inspectorTitle, Hint: "details", Content: inspectorContent, Focused: m.focus == paneInspector},
	}
	modal := m.renderOverlay(renderer)
	hints := "? help  ctrl+k commands  tab panes"
	if m.width < 60 {
		hints = "? help  ^K cmds  Tab"
	}
	status := &tideui.StatusBar{Left: m.statusLeft(renderer), Right: hints}
	mode := tideui.ThreeColumn
	if m.compactLayout() {
		mode = tideui.Tabbed
		panes[paneInspector].Title = "Inspector"
		panes[paneActivity].Title = emptyAs(strings.SplitN(activityTitle, ":", 2)[0], "Activity")
	}
	return topbar + "\n" + renderer.Render(tideui.Layout{
		Width:        m.width,
		Height:       m.height - 1,
		Mode:         mode,
		Panes:        panes,
		Status:       status,
		Modal:        modal,
		ColumnRatios: m.columnRatios(),
	})
}

// renderCollapsedPane is Tree/Inspector's content while logsExpanded —
// just icon reusing the tree-row collapse/expand glyph language (▸/▾,
// see the project-row collapse feature), vertically centered in a
// background-filled column so the sliver still reads as "part of the
// layout, temporarily shrunk" rather than an empty gap.
func renderCollapsedPane(renderer tideui.Renderer, width, height int, icon string) string {
	width, height = max(1, width), max(1, height)
	blank := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Width(width).Render("")
	iconLine := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Foreground(renderer.Styles.Theme.Dimmed).Width(width).Align(lipgloss.Center).Render(icon)
	lines := make([]string, height)
	for i := range lines {
		lines[i] = blank
	}
	lines[height/2] = iconLine
	return strings.Join(lines, "\n")
}

func (m Model) activityHeader() (string, string) {
	switch m.mode {
	case activityProblems:
		return "Problems", "activity"
	case activityStats:
		if selected := m.selectedContainer(); selected != nil {
			return "Stats: " + containerTitle(*selected), "activity"
		}
		return "Stats", "activity"
	default:
		if m.stackLogs != "" {
			return "Logs: stack " + m.stackLogs, "logs"
		}
		if selected := m.selectedContainer(); selected != nil {
			return "Logs: " + containerTitle(*selected), "logs"
		}
		return "Activity", "logs"
	}
}

func containerTitle(ctr domain.Container) string {
	return ctr.DisplayName()
}

// renderTopbar's left segment used to be built from two independent,
// self-contained Style.Render() calls (StatusNotice for the "WHAT THE
// DOCK?!" badge, StatusBar for the host name) concatenated together, with
// the WHOLE aligned left+gap+right string then wrapped in one more outer
// StatusBar.Width(width).Render() call. Each independent Render() emits
// its own absolute reset at its end — so the notice badge's reset (or the
// host-name segment's own) wiped out that outer wrap's background for
// everything after it, leaving the gap and the "Docker connected..."
// status text on the right with no background at all. Confirmed present
// on every screen and every theme (light themes make it starkly visible —
// a black gap in an otherwise light-colored bar). backgroundSpan restores
// explicitly back to StatusBar's own colors instead of resetting, so
// nothing after it needs to inherit anything from a wrap a reset could
// kill — the rest of the line can go back to being plain, unstyled text
// exactly as it was, now safely inside the one outer wrap all the way
// through.
func (m Model) renderTopbar(renderer tideui.Renderer) string {
	width := max(1, m.width)
	// StatusBar itself carries a real Padding(0, 1) (tideui's own style,
	// not something this func adds) that reserves 2 columns on top of
	// whatever Width(width) is given below — content built to the full
	// width here always overflowed the box by exactly those 2 columns,
	// which lipgloss's Render() silently fixed by word-wrapping onto a
	// second line instead of erroring, pushing the entire app down one
	// row on every single screen at every terminal size. contentWidth is
	// the actual usable space once that padding is accounted for.
	contentWidth := max(1, width-2)
	statusBarBG, _ := renderer.Styles.StatusBar.GetBackground().(lipgloss.Color)
	statusBarFG := styleForeground(renderer.Styles.StatusBar, renderer.Styles.Theme.Fg)
	noticeBG, _ := renderer.Styles.StatusNotice.GetBackground().(lipgloss.Color)
	noticeFG := styleForeground(renderer.Styles.StatusNotice, renderer.Styles.Theme.Fg)
	// The extra leading/trailing spaces folded into these two strings
	// (beyond " WHAT THE DOCK?! " and " "+hostname's own literal spaces)
	// replicate StatusNotice/StatusBar's own Padding(0,1) by hand —
	// backgroundSpan colors exactly the text it's given and doesn't apply
	// a Style's Padding, unlike the two independent Style.Render() calls
	// this used to be built from.
	left := backgroundSpan("  WHAT THE DOCK?!  ", noticeBG, noticeFG, statusBarBG, statusBarFG, true) +
		"  " + m.provider.Host().Name + " "
	if current, ok := m.clipboard.Current(); ok {
		left += "[YANK: " + short(current.Name, 24) + "] "
	}
	right := fmt.Sprintf("Docker connected · %d stacks · %d containers · %d problems",
		m.snapshotStackRowCount(), m.snapshotContainerCount(), len(m.snapshotProblems()))
	if m.compactLayout() {
		left = short(m.provider.Host().Name, max(5, width/3))
		right = fmt.Sprintf("%d containers · %d problems", m.snapshotContainerCount(), len(m.snapshotProblems()))
	}
	if m.loading && m.snapshot.Refreshed.IsZero() {
		right = "Connecting to Docker…"
	}
	if m.statusErr {
		right = topbarStatusLine(m.status)
	}
	return renderer.Styles.StatusBar.Width(width).Render(alignText(left, right, contentWidth))
}

func (m Model) snapshotStackRowCount() int {
	count := 0
	for _, project := range m.snapshot.Projects {
		containers := 0
		for _, service := range project.Services {
			containers += len(service.Containers)
		}
		if containers > 1 {
			count++
		}
	}
	return count
}

func (m Model) snapshotContainerCount() int {
	count := len(m.snapshot.Standalone)
	for _, project := range m.snapshot.Projects {
		for _, service := range project.Services {
			count += len(service.Containers)
		}
	}
	return count
}

// topbarStatusLine collapses a possibly multi-line status message (a
// failed docker/compose command's raw combined output is often several
// lines — a port conflict plus surrounding CLI context) down to the one
// line the topbar actually has room for. Passing multi-line text straight
// into alignText/Width().Render() below is exactly the shape of bug that
// made the topbar itself wrap onto a second line — content measuring
// wider (or, here, taller) than the box gets silently mangled rather than
// erroring. The full message is still readable in full via the app log
// (see recordAppLog), which is why this only needs to point there instead
// of trying to cram everything in.
func topbarStatusLine(status string) string {
	lines := strings.Split(strings.TrimSpace(status), "\n")
	first := strings.TrimSpace(lines[0])
	extra := 0
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) != "" {
			extra++
		}
	}
	if extra > 0 {
		first += fmt.Sprintf("  (+%d more line(s) — settings > view app log)", extra)
	}
	return first
}

func (m Model) renderTree(renderer tideui.Renderer) string {
	if m.statusErr && len(m.rows) == 0 {
		return renderer.Styles.DetailMeta.Render("Docker state is unavailable.\n\n" + m.status)
	}
	width := max(1, m.leftPaneWidth()-2)
	if len(m.rows) == 0 {
		message := "No containers found on this host."
		switch {
		case m.loading:
			message = "Loading containers..."
		case m.filter != "":
			message = "No matches for " + m.filter
		}
		return m.withPaneActionStrip(renderer, paneTree, width, padPlainLine(renderer.Styles.DetailMeta, message, width))
	}
	lines := make([]string, 0, len(m.rows))
	for i, row := range m.rows {
		selected := i == m.cursor
		prefix := strings.Repeat("  ", row.depth)
		suffix := ""
		text := row.label
		switch row.kind {
		case rowProject:
			if m.filter == "" && m.collapsed[row.project] {
				prefix += "▸ "
			} else {
				prefix += "▾ "
			}
		case rowService:
			prefix += "  "
		case rowContainer:
			healthColor := inspectorStatusColor(*row.container)
			baseFg := rowForeground(renderer, selected, row.muted)
			prefix += healthSpan(statusGlyph(*row.container), healthColor, baseFg) + " "
			suffix = healthSpan(statusText(*row.container), healthColor, baseFg)
			text = containerTitle(*row.container)
			// Dead is the one state that's actually gone, not just
			// stopped/unhealthy — coloring only the small glyph and the
			// trailing status word (as every other state does) left it
			// easy to miss in a scrolling list; the name itself needs to
			// read as red too, the same way the log pane's own health
			// header already colors a selected container's full title.
			if row.container.State == domain.StateDead {
				text = healthSpan(text, healthColor, baseFg)
			}
		case rowSection:
			prefix += ""
		}
		lines = append(lines, renderer.RenderRow(tideui.Row{Prefix: prefix, Text: text, Suffix: suffix, Selected: selected, Muted: row.muted}, width))
	}
	start, end := visibleRange(len(lines), m.cursor, m.treeVisibleRows())
	content := strings.Join(lines[start:end], "\n")
	return m.withPaneActionStrip(renderer, paneTree, width, content)
}

// visibleRange returns the [start, end) window of size at most limit that
// keeps cursor in view, centering on it when the content overflows the
// window. Mirrors tideui's own picker.go windowing so the tree pane scrolls
// to follow the selection the same way tideui's built-in list widgets do.
func visibleRange(total, cursor, limit int) (int, int) {
	if limit >= total {
		return 0, total
	}
	start := cursor - limit/2
	start = clamp(start, 0, total-limit)
	return start, start + limit
}

// rowForeground returns the foreground color RenderRow will use for a row in
// the given state, so a colored span within that row can restore it exactly.
func rowForeground(renderer tideui.Renderer, selected, muted bool) lipgloss.Color {
	style := renderer.Styles.Item
	switch {
	case selected:
		style = renderer.Styles.ItemSelected
	case muted:
		style = renderer.Styles.ItemMuted
	}
	return styleForeground(style, renderer.Styles.Theme.Fg)
}

// styleForeground returns a style's resolved foreground color, so a colored
// span rendered through that style can restore it exactly.
func styleForeground(style lipgloss.Style, fallback lipgloss.Color) lipgloss.Color {
	if c, ok := style.GetForeground().(lipgloss.Color); ok {
		return c
	}
	return fallback
}

// healthSpan colors text without a trailing SGR reset, so it can sit inside a
// RenderRow prefix/suffix without clobbering the row's own background.
func healthSpan(text string, color, restore lipgloss.Color) string {
	return ansi.NewStyle().ForegroundColor(color).String() + text +
		ansi.NewStyle().ForegroundColor(restore).String()
}

// padPlainLine truncates plain (no embedded ANSI) text to width and
// renders it through style so the result is always exactly one line at
// exactly width, with style's own background covering every cell. A bare
// style.Width(width).Render(text) would word-wrap onto multiple lines
// once text exceeds width — fine for the AI-insight/problem-detail text
// this app deliberately wraps via wrapInsightText, but wrong for the
// short single-line status/placeholder messages this helper is for
// ("Select a container...", "No logs match...", etc.), which are meant
// to stay one line no matter how narrow the pane gets. Still fills the
// full width with style's background, which a bare style.Render(text)
// (no Width at all) does not — see this codebase's several "stray
// colored box" bug reports for what happens without it.
func padPlainLine(style lipgloss.Style, text string, width int) string {
	return style.Width(width).Render(ansi.Truncate(text, width, "…"))
}

func (m Model) renderActivity(renderer tideui.Renderer) string {
	if m.mode == activityStats {
		content, width := m.renderStatsContent(renderer)
		return m.withPaneActionStrip(renderer, paneActivity, width, content)
	}
	if m.mode == activityProblems {
		content, width := m.renderProblemsSplit(renderer)
		return m.withPaneActionStrip(renderer, paneActivity, width, content)
	}
	width := m.centerPaneWidth() - 2
	if width < 20 {
		width = 20
	}
	if m.selected == nil && m.stackLogs == "" {
		return m.withPaneActionStrip(renderer, paneActivity, width, renderer.Styles.DetailMeta.Render("Select a container to view live logs."))
	}
	if m.logErr != nil {
		return m.withPaneActionStrip(renderer, paneActivity, width, renderer.Styles.StatusError.Render(friendlyDockerError(m.logErr)))
	}
	if len(m.logLines) == 0 {
		target := m.stackLogs
		if m.selected != nil {
			target = containerTitle(*m.selected)
		}
		return m.withPaneActionStrip(renderer, paneActivity, width, padPlainLine(renderer.Styles.DetailMeta, "Waiting for logs from "+target+"…", width))
	}
	filtered := m.visibleLogLines()
	if len(filtered) == 0 {
		return m.withPaneActionStrip(renderer, paneActivity, width, renderer.Styles.DetailMeta.Render(m.emptyLogFilterMessage()))
	}
	visible := m.logVisibleRows()
	start := m.logStartIndex(len(filtered), visible)
	end := min(len(filtered), start+visible)
	lines := make([]string, 0, end-start+1)
	header := m.logPositionIndicator(len(filtered), visible)
	if m.settings.LogHealthColor && m.selected != nil {
		healthColor := inspectorStatusColor(*m.selected)
		baseFg := styleForeground(renderer.Styles.DetailMeta, renderer.Styles.Theme.Dimmed)
		header = healthSpan(statusGlyph(*m.selected), healthColor, baseFg) + " " +
			healthSpan(containerTitle(*m.selected), healthColor, baseFg) + "  " + header
	}
	lines = append(lines, renderer.Styles.DetailMeta.Width(width).Render(header))
	for _, line := range filtered[start:end] {
		// ansi.Truncate first, then Width to pad (not wrap) — logVisibleRows/
		// logStartIndex both assume one log line occupies exactly one
		// terminal row, so a long line must be cut to fit, never wrapped
		// onto extra rows. Word-wrapping pre-styled content here also hit a
		// real rendering bug: lipgloss's wrap-width measurement miscounts
		// backgroundSpan's "restore to a specific color" close sequence
		// (not a plain reset), splitting words mid-token once any part of
		// the line carried a background span — reported live as "why does
		// it change wrapping" once live filter highlighting made that
		// common. Truncating first means Width() only ever pads, never
		// triggers that wrap path at all.
		rendered := ansi.Truncate(renderLogLine(renderer, m.settings.LogColor, m.logFilter, line), width, "…")
		lines = append(lines, renderer.Styles.DetailBody.Width(width).Render(rendered))
	}
	return m.withPaneActionStrip(renderer, paneActivity, width, strings.Join(lines, "\n"))
}

func (m Model) logStartIndex(total, visible int) int {
	if total <= 0 {
		return 0
	}
	maxStart := max(0, total-visible)
	if m.logFollow {
		return maxStart
	}
	return clamp(m.logScroll, 0, maxStart)
}

func (m Model) logPositionIndicator(total, visible int) string {
	if total == 0 {
		return strings.Join(append([]string{"tail"}, m.logFilterChips()...), " · ")
	}
	start := m.logStartIndex(total, visible)
	end := min(total, start+visible)
	chips := m.logFilterChips()
	if m.logFollow {
		position := fmt.Sprintf("tail %d/%d", total, total)
		if total > visible {
			position = "▲ " + position + " · bottom"
		}
		return strings.Join(append([]string{position}, chips...), " · ")
	}
	position := fmt.Sprintf("paused %d-%d/%d", start+1, end, total)
	switch {
	case start == 0 && end == total:
		// Everything fits on screen; nothing to scroll.
	case start == 0:
		position = "▼ " + position + " · top"
	case end == total:
		position = "▲ " + position + " · bottom"
	default:
		position = "▲▼ " + position
	}
	return strings.Join(append([]string{position}, chips...), " · ")
}

func (m Model) logFilterChips() []string {
	var chips []string
	if query := strings.TrimSpace(m.logFilter); query != "" {
		chips = append(chips, "filter "+query)
	}
	if m.logLevel != logSeverityAll {
		chips = append(chips, m.logLevel.String())
	}
	return chips
}

func (m Model) emptyLogFilterMessage() string {
	query := strings.TrimSpace(m.logFilter)
	if query == "" && m.logLevel == logSeverityAll {
		return "No logs match."
	}
	var target string
	if query != "" {
		target = fmt.Sprintf("%q", query)
	}
	if m.logLevel != logSeverityAll {
		if target != "" {
			target += " · "
		}
		target += m.logLevel.String()
	}
	return "No logs match " + target + " · esc clear"
}

var (
	logTimestampPattern  = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T[^\s]+|\d{2}:\d{2}:\d{2})`)
	logSeverityPattern   = regexp.MustCompile(`(?i)(\[(?:ERR|ERROR|WRN|WARN|INF|INFO|DBG|DEBUG)\]|\b(?:ERROR|ERR|WARN|WRN|INFO|INF|DEBUG|DBG)\b)`)
	logHTTPStatusPattern = regexp.MustCompile(`\b([1-5][0-9]{2})\b`)
	logHTTPMethodPattern = regexp.MustCompile(`\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\b`)
)

func (m Model) visibleLogLines() []string {
	query := strings.ToLower(strings.TrimSpace(m.logFilter))
	if query == "" && m.logLevel == logSeverityAll {
		return m.logLines
	}
	lines := make([]string, 0, len(m.logLines))
	for _, line := range m.logLines {
		if !matchesLogFilter(line, query, m.logLevel) {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func (m Model) matchesLogFilter(line string) bool {
	return matchesLogFilter(line, strings.ToLower(strings.TrimSpace(m.logFilter)), m.logLevel)
}

func matchesLogFilter(line, query string, level logSeverityFilter) bool {
	return (query == "" || strings.Contains(strings.ToLower(line), query)) && logLineMatchesSeverity(line, level)
}

func logLineMatchesSeverity(line string, filter logSeverityFilter) bool {
	if filter == logSeverityAll {
		return true
	}
	severity := logLineSeverity(line)
	switch filter {
	case logSeverityErrors:
		return severity == "ERROR" || severity == "ERR"
	case logSeverityWarnings:
		return severity == "WARN" || severity == "WRN"
	case logSeverityInfo:
		return severity == "INFO" || severity == "INF"
	default:
		return true
	}
}

func logLineSeverity(line string) string {
	for start := 0; start < len(line); {
		end := start
		if isLogSpace(line[start]) {
			start++
			continue
		}
		for end < len(line) && !isLogSpace(line[end]) {
			end++
		}
		token := line[start:end]
		if logSeverityPattern.MatchString(token) {
			return strings.Trim(strings.ToUpper(token), "[]")
		}
		start = end
	}
	return ""
}

func renderLogLine(renderer tideui.Renderer, mode logColorMode, query, line string) string {
	var out strings.Builder
	for start := 0; start < len(line); {
		end := start
		if isLogSpace(line[start]) {
			for end < len(line) && isLogSpace(line[end]) {
				end++
			}
			out.WriteString(line[start:end])
			start = end
			continue
		}
		for end < len(line) && !isLogSpace(line[end]) {
			end++
		}
		token := line[start:end]
		rendered := renderLogToken(renderer, mode, token, start == 0)
		out.WriteString(renderLogMatch(renderer, query, token, rendered))
		start = end
	}
	return out.String()
}

// renderLogToken colors one token via foregroundSpan rather than a
// self-contained lipgloss.NewStyle().Background(...).Render(...) call —
// the regression fix for a background bug reported live: renderLogLine
// concatenates many independently-built pieces (colored tokens, plain
// words, raw whitespace runs) into one line that's only ever wrapped in
// an outer background style ONCE, by its caller (renderActivity's
// DetailBody.Width(width).Render(...)). A self-contained Style.Render()
// call emits its own *absolute* reset at the end — not a "restore the
// outer style" reset — so every colored token (a timestamp, an HTTP
// method/status, a severity keyword) was wiping out that outer
// background for every character after it, until the next colored token
// re-established a background of its own. On any log line with at least
// one colored token — the common case under the default "full" log
// color mode — everything after the first one lost its background,
// showing raw terminal default instead of the theme's own. foregroundSpan
// only ever changes foreground/bold (see its own doc comment), so nesting
// it inside the one continuous outer Render call here can never touch
// that call's own background.
func renderLogToken(renderer tideui.Renderer, mode logColorMode, token string, first bool) string {
	if mode == logColorMono {
		return token
	}
	baseFg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
	trimmed := strings.Trim(token, `[](),;:"'`)
	switch {
	case first && logTimestampPattern.MatchString(token) && (mode == logColorFull || mode == logColorHTTP || mode == logColorSeverity):
		return foregroundSpan(token, activePalette.Alt, baseFg, false)
	case logHTTPMethodPattern.MatchString(trimmed) && (mode == logColorFull || mode == logColorHTTP):
		return foregroundSpan(token, activePalette.Info, baseFg, true)
	case logHTTPStatusPattern.MatchString(trimmed) && (mode == logColorFull || mode == logColorHTTP):
		return foregroundSpan(token, httpStatusColor(trimmed), baseFg, true)
	case logSeverityPattern.MatchString(token) && (mode == logColorFull || mode == logColorSeverity):
		return foregroundSpan(token, logSeverityColor(token), baseFg, true)
	default:
		return token
	}
}

// renderLogMatch highlights just the matching characters within a
// filter-matched token — not the whole token — via backgroundSpan instead
// of a self-contained Style.Render() call: same fix, same reasoning as
// renderLogToken's own doc comment, just for a span that genuinely needs
// to change background (the match highlight), not only foreground:
// backgroundSpan explicitly restores to the surrounding line's own
// background/foreground afterward instead of emitting an absolute reset.
// Whole-token highlighting was the original (and, reported live, wrong)
// behavior: typing a single common letter like "f" highlighted every word
// containing an "f" anywhere, in full, instead of just the "f" — the
// opposite of what live, character-by-character highlighting is supposed
// to show as you type. The non-matching prefix/suffix render plain (any
// per-token color renderLogToken already carried is dropped for the whole
// token, same as before this fix, just no longer forcibly extended across
// characters that don't actually match).
//
// The purple/white pair is fixed, not theme-derived — the same choice
// renderLogToken already makes for timestamps/HTTP methods/severity
// keywords. Theme.Selected is used elsewhere for ordinary row selection,
// so reusing it here made a live search match look like just another
// selected row instead of standing out against arbitrary log text.
func renderLogMatch(renderer tideui.Renderer, query, token, rendered string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return rendered
	}
	tokenRunes, queryRunes := []rune(token), []rune(query)
	start := runeIndexFold(tokenRunes, queryRunes)
	if start < 0 {
		return rendered
	}
	end := start + len(queryRunes)
	matchBg := activePalette.Alt2
	const matchFg = lipgloss.Color("#ffffff")
	baseFg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
	match := backgroundSpan(string(tokenRunes[start:end]), matchBg, matchFg, renderer.Styles.Theme.Bg, baseFg, true)
	return string(tokenRunes[:start]) + match + string(tokenRunes[end:])
}

// runeIndexFold returns the index of needle's first case-insensitive
// occurrence in haystack, both already decoded to runes — rune-based
// rather than strings.Index on strings.ToLower'd text, so a match
// position is never computed from a byte offset that could land inside a
// multi-byte character if lowercasing ever changed a string's byte
// length (rare, but real, for some non-ASCII casing). Returns -1 if
// needle is empty or not found.
func runeIndexFold(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j, r := range needle {
			if unicode.ToLower(haystack[i+j]) != unicode.ToLower(r) {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func isLogSpace(char byte) bool {
	return char == ' ' || char == '\t'
}

func httpStatusColor(status string) lipgloss.Color {
	switch {
	case strings.HasPrefix(status, "5"):
		return activePalette.Bad
	case strings.HasPrefix(status, "4"):
		return activePalette.Warn
	case strings.HasPrefix(status, "3"):
		return activePalette.Warn
	case strings.HasPrefix(status, "2"):
		return activePalette.OK
	default:
		return activePalette.Muted
	}
}

func logSeverityColor(severity string) lipgloss.Color {
	normalized := strings.Trim(strings.ToUpper(severity), "[]")
	switch normalized {
	case "ERROR", "ERR":
		return activePalette.Bad
	case "WARN", "WRN":
		return activePalette.Warn
	case "DEBUG", "DBG":
		return activePalette.Muted
	default:
		return activePalette.OK
	}
}

func (m Model) renderStatsContent(renderer tideui.Renderer) (string, int) {
	ctr := m.selectedContainer()
	width := m.centerPaneWidth() - 2
	if width < 20 {
		width = 20
	}
	if ctr == nil {
		return renderer.Styles.DetailMeta.Render("Select a container to view stats."), width
	}
	stats := m.stats
	if stats != nil && stats.ID != ctr.ID {
		stats = nil
	}
	history := m.statsHistory[ctr.ID]
	// statsLoading only shows the spinner for a genuine first load (see
	// statsTickMsg in model.go — background polls never re-arm it), so this
	// stays a one-time animation, not a flash that repeats every poll. A
	// stats fetch that keeps failing keeps this a quiet blank spacer row
	// rather than surfacing statsErr as text (see
	// TestStatsViewOmitsSampledNoticeAfterStatsLoad) — deliberate, not an
	// oversight.
	header := renderer.Styles.DetailMeta.Render("")
	if m.statsLoading {
		header = renderer.Styles.DetailMeta.Render(spinnerGlyph(m.statusPulseFrame) + " loading stats…")
	}
	lines := []string{
		header,
		renderStatRow(renderer, m.settings, width, "CPU", cpuStatGraph(stats, history), formatCPU(stats), activePalette.Info),
		renderStatRow(renderer, m.settings, width, "Memory", uintStatGraph(history.Memory, history.maxMemory, memoryLevel(stats), formatByteDelta, formatBytes), formatMemoryStats(stats), activePalette.OK),
		renderStatRow(renderer, m.settings, width, "Net In", uintStatGraph(history.NetworkRx, history.maxNetwork, byteLevel(statsNetworkRx(stats)), formatByteDelta, formatBytes), formatBytes(statsNetworkRx(stats)), activePalette.Alt),
		renderStatRow(renderer, m.settings, width, "Net Out", uintStatGraph(history.NetworkTx, history.maxNetwork, byteLevel(statsNetworkTx(stats)), formatByteDelta, formatBytes), formatBytes(statsNetworkTx(stats)), activePalette.Alt),
		renderStatRow(renderer, m.settings, width, "Disk IO", uintStatGraph(history.BlockTotal, history.maxBlock, byteLevel(statsBlockTotal(stats)), formatByteDelta, formatBytes), formatBytes(statsBlockRead(stats))+" / "+formatBytes(statsBlockWrite(stats)), activePalette.Warn),
		"",
		renderStatRow(renderer, restartsRowSettings(m.settings), width, "Restarts", staticStatGraph(staticGraphGlyph(m.settings, restartLevel(ctr.RestartCount)), restartLevel(ctr.RestartCount)), fmt.Sprintf("%d", ctr.RestartCount), restartColor(ctr.RestartCount)),
		renderStatRowSuffixColor(renderer, m.settings, width, "Uptime", staticStatGraph(staticGraphGlyph(m.settings, uptimeLevel(ctr.Created)), uptimeLevel(ctr.Created)), uptimeText(*ctr), activePalette.Alt2, uptimeColor(ctr.Created)),
		renderStatRow(renderer, m.settings, width, "PIDs", uintStatGraph(history.PIDs, history.maxPIDs, pidsLevel(stats), formatCountDelta, formatPIDCount), formatPIDs(stats), "#6fd6c9"),
		renderer.RenderRow(tideui.Row{Prefix: "State    ", Text: statusText(*ctr), Suffix: containerTitle(*ctr)}, width),
	}
	if m.focus == paneActivity {
		limit := max(1, m.activityVisibleRows()-2)
		lines = lines[:min(len(lines), limit)]
	}
	return strings.Join(lines, "\n"), width
}

type statGraph struct {
	values        []float64
	maxValue      float64
	fallbackLevel int
	delta         string
	peak          string
	static        string
}

func statsCPU(stats *domain.ContainerStats) float64 {
	if stats == nil {
		return 0
	}
	return stats.CPUPercent
}

func statsNetworkRx(stats *domain.ContainerStats) uint64 {
	if stats == nil {
		return 0
	}
	return stats.NetworkRx
}

func statsNetworkTx(stats *domain.ContainerStats) uint64 {
	if stats == nil {
		return 0
	}
	return stats.NetworkTx
}

func statsBlockRead(stats *domain.ContainerStats) uint64 {
	if stats == nil {
		return 0
	}
	return stats.BlockRead
}

func statsBlockWrite(stats *domain.ContainerStats) uint64 {
	if stats == nil {
		return 0
	}
	return stats.BlockWrite
}

func statsBlockTotal(stats *domain.ContainerStats) uint64 {
	return statsBlockRead(stats) + statsBlockWrite(stats)
}

func percentLevel(value float64) int {
	switch {
	case value >= 80:
		return 7
	case value >= 60:
		return 6
	case value >= 40:
		return 5
	case value >= 20:
		return 4
	case value > 0:
		return 3
	default:
		return 1
	}
}

func memoryLevel(stats *domain.ContainerStats) int {
	if stats == nil || stats.MemoryUsage == 0 {
		return 1
	}
	if stats.MemoryLimit == 0 {
		return byteLevel(stats.MemoryUsage)
	}
	return percentLevel(float64(stats.MemoryUsage) / float64(stats.MemoryLimit) * 100)
}

func byteLevel(value uint64) int {
	switch {
	case value >= 1<<30:
		return 7
	case value >= 512<<20:
		return 6
	case value >= 128<<20:
		return 5
	case value >= 32<<20:
		return 4
	case value > 0:
		return 3
	default:
		return 1
	}
}

func pidsLevel(stats *domain.ContainerStats) int {
	if stats == nil {
		return 1
	}
	switch {
	case stats.PIDs >= 100:
		return 7
	case stats.PIDs >= 50:
		return 6
	case stats.PIDs >= 20:
		return 5
	case stats.PIDs > 0:
		return 3
	default:
		return 1
	}
}

func cpuStatGraph(stats *domain.ContainerStats, history statsHistory) statGraph {
	if len(history.CPU) == 0 {
		return statGraph{fallbackLevel: percentLevel(statsCPU(stats))}
	}
	maxValue := history.maxCPU
	if maxValue < 100 {
		maxValue = 100
	}
	return statGraph{
		values:        history.CPU,
		maxValue:      maxValue,
		fallbackLevel: percentLevel(statsCPU(stats)),
		delta:         formatPercentDelta(floatDelta(history.CPU)),
		// history.maxCPU, not maxValue above — maxValue is floored at 100
		// as the graph's scale ceiling, not the real historical peak.
		peak: fmt.Sprintf("peak %.1f%%", history.maxCPU),
	}
}

func uintStatGraph(values []uint64, maxValue uint64, fallbackLevel int, formatDelta func(int64) string, formatPeak func(uint64) string) statGraph {
	if len(values) == 0 || maxValue == 0 {
		return statGraph{fallbackLevel: fallbackLevel}
	}
	asFloat := make([]float64, 0, len(values))
	for _, value := range values {
		asFloat = append(asFloat, float64(value))
	}
	return statGraph{
		values:        asFloat,
		maxValue:      float64(maxValue),
		fallbackLevel: fallbackLevel,
		delta:         formatDelta(uintDelta(values)),
		peak:          "peak " + formatPeak(maxValue),
	}
}

func staticStatGraph(value string, fallbackLevel int) statGraph {
	return statGraph{static: value, fallbackLevel: fallbackLevel}
}

// renderStatRow builds the row's Text itself instead of leaving Prefix/
// Text/Suffix alignment to RenderRow's alignRow: alignRow pads the gap
// between Text and Suffix with bare, unstyled spaces baked directly into
// the string, and RenderRow's own outer style only paints padding *it*
// appends via Width(), not padding already present in the string it's
// given — so that gap falls through to the raw terminal default the moment
// anything before it (the meter or sparkline glyphs) has already emitted
// its own background and reset. Computing the same budget alignRow would
// (prefixWidth=9, one space before a non-empty suffix) and filling every
// byte of it here, with an explicit background, leaves alignRow nothing
// unstyled to pad.
func renderStatRow(renderer tideui.Renderer, settings appSettings, width int, label string, graph statGraph, suffix string, color lipgloss.Color) string {
	// The suffix number defaults to the exact same color statHeatColor
	// would give the graph itself (same level, same color input) — see
	// renderStatRowSuffixColor's doc comment for the one row (Uptime)
	// that needs a different signal here instead.
	suffixColor := statHeatColor(settings, graphLevel(settings, graph), color, renderer)
	return renderStatRowSuffixColor(renderer, settings, width, label, graph, suffix, color, suffixColor)
}

// renderStatRowSuffixColor is renderStatRow with an explicit suffix
// color instead of the auto-derived one, for a row whose real signal
// isn't the same thing driving its graph's level — see uptimeColor's
// doc comment for why Uptime needs this.
func renderStatRowSuffixColor(renderer tideui.Renderer, settings appSettings, width int, label string, graph statGraph, suffix string, color, suffixColor lipgloss.Color) string {
	bg := renderer.Styles.Theme.Bg
	const prefixWidth = 9
	remaining := max(0, width-prefixWidth)
	suffixWidth := lipgloss.Width(suffix)
	gap := 0
	if suffix != "" {
		gap = 1
	}
	room := max(0, remaining-suffixWidth-gap)

	var text string
	if room >= 8 {
		text = renderHybridGraph(renderer, settings, graph, color, room)
	}
	pad := lipgloss.NewStyle().Width(max(0, room-lipgloss.Width(text))).Background(bg).Render("")
	line := text + pad
	if suffix != "" {
		line += lipgloss.NewStyle().Background(bg).Render(" ") + renderer.Styles.DetailBody.Copy().Foreground(suffixColor).Render(suffix)
	}
	return renderer.RenderRow(tideui.Row{Prefix: fmt.Sprintf("%-9s", label), Text: line}, width)
}

func renderHybridGraph(renderer tideui.Renderer, settings appSettings, graph statGraph, color lipgloss.Color, width int) string {
	if width < 12 {
		return renderSparkline(renderer, settings, graph, color, width)
	}
	// The gauge style's own bar is already a proportional fill — pairing
	// it with the old 5-segment meter would show the same information
	// twice, so gauge skips the meter and lets the bar fill the space
	// the meter would otherwise have taken.
	meter := ""
	sparkWidth := width
	if settings.GraphStyle != graphStyleGauge {
		meter = renderMeter(renderer, settings, graphLevel(settings, graph), color)
		sparkWidth = width - lipgloss.Width(meter) - 2
	}
	delta := graph.delta
	if !settings.ShowDeltas {
		delta = ""
	}
	if delta != "" && width >= 24 {
		deltaWidth := lipgloss.Width(delta) + 2
		if sparkWidth-deltaWidth >= 6 {
			sparkWidth -= deltaWidth
		} else {
			delta = ""
		}
	} else {
		delta = ""
	}
	// Peak gets whatever room delta didn't already claim — same width
	// gate, checked second so an already-tight row still prefers the more
	// established delta signal over the newer peak one.
	peak := graph.peak
	if peak != "" && width >= 24 {
		peakWidth := lipgloss.Width(peak) + 2
		if sparkWidth-peakWidth >= 6 {
			sparkWidth -= peakWidth
		} else {
			peak = ""
		}
	} else {
		peak = ""
	}
	spark := renderSparkline(renderer, settings, graph, color, max(1, sparkWidth))
	parts := []string{spark}
	if meter != "" {
		parts = []string{meter, spark}
	}
	if delta != "" {
		parts = append(parts, renderer.Styles.DetailMeta.Render(delta))
	}
	if peak != "" {
		parts = append(parts, renderer.Styles.DetailMeta.Render(peak))
	}
	// The gap between parts is otherwise a bare, unstyled string — same
	// falls-through-to-default issue as the suffix above.
	gap := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Render("  ")
	return strings.Join(parts, gap)
}

// renderGaugeBar draws the graphStyleGauge look: a single thin progress
// bar for the latest value, rather than a glyph-per-sample history —
// value/maxValue as a fraction of width columns of "━", one "╸" leading-edge
// cap at the fill boundary, and "─" for the remainder.
func renderGaugeBar(renderer tideui.Renderer, settings appSettings, value, maxValue float64, color lipgloss.Color, width int) string {
	width = max(1, width)
	frac := 0.0
	if maxValue > 0 {
		frac = value / maxValue
		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}
	}
	filled := clamp(int(frac*float64(width)+0.5), 0, width)
	level := clamp(int(frac*7)+1, 1, 7)
	hotColor := statHeatColor(settings, level, color, renderer)
	bg := renderer.Styles.Theme.Bg
	dimmed := renderer.Styles.Theme.Dimmed

	switch {
	case filled <= 0:
		return lipgloss.NewStyle().Background(bg).Foreground(dimmed).Render(strings.Repeat("─", width))
	case filled >= width:
		return lipgloss.NewStyle().Background(bg).Foreground(hotColor).Bold(true).Render(strings.Repeat("━", width))
	default:
		fill := lipgloss.NewStyle().Background(bg).Foreground(hotColor).Bold(true).Render(strings.Repeat("━", filled-1) + "╸")
		rest := lipgloss.NewStyle().Background(bg).Foreground(dimmed).Render(strings.Repeat("─", width-filled))
		return fill + rest
	}
}

func renderMeter(renderer tideui.Renderer, settings appSettings, level int, color lipgloss.Color) string {
	level = clamp(level, 1, 7)
	filled := clamp((level+1)/2, 1, 5)
	hotColor := statHeatColor(settings, level, color, renderer)
	full := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Foreground(hotColor).Bold(true).Render(strings.Repeat("▓", filled))
	empty := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Foreground(renderer.Styles.Theme.Dimmed).Render(strings.Repeat("░", 5-filled))
	return full + empty
}

func renderSparkline(renderer tideui.Renderer, settings appSettings, graph statGraph, color lipgloss.Color, width int) string {
	width = max(1, width)
	glyphs := graphGlyphs(settings)
	if graph.static != "" {
		return styleGraphGlyphs(renderer, settings, graph.static, graph.fallbackLevel, color)
	}
	if settings.GraphStyle == graphStyleGauge {
		if len(graph.values) == 0 || graph.maxValue <= 0 {
			return renderGaugeBar(renderer, settings, 0, 1, color, width)
		}
		return renderGaugeBar(renderer, settings, graph.values[len(graph.values)-1], graph.maxValue, color, width)
	}
	if settings.GraphStyle == graphStyleBraille {
		return renderBrailleGraph(renderer, settings, graph.values, graph.maxValue, color, width, renderer.Styles.Theme.Bg)
	}
	if len(graph.values) == 0 || graph.maxValue <= 0 {
		level := clamp(graph.fallbackLevel, 1, len(glyphs))
		return styleGraphGlyphs(renderer, settings, strings.Join(glyphs[:level], ""), level, color)
	}
	// Each bar takes 1+spacing columns (bars' spaced style takes 2: the
	// glyph plus its trailing blank), so fewer values fit in the same
	// width budget than a style with no spacing — callers size width in
	// total columns, not glyph count, so this keeps that contract intact
	// rather than letting a spaced sparkline overflow it.
	unit := 1 + graphGlyphSpacing(settings)
	maxValues := max(1, width/unit)
	values := graph.values
	if settings.GraphStyle == graphStyleWave {
		values = smoothSeries(values) // wave rounds single-poll spikes into the trend
	}
	if len(values) > maxValues {
		values = values[len(values)-maxValues:]
	}
	bg := renderer.Styles.Theme.Bg
	spacing := graphGlyphSpacing(settings)
	out := make([]string, 0, len(values))
	for _, value := range values {
		level := graphValueLevel(settings, value, graph.maxValue)
		glyph := glyphs[level-1]
		cell := lipgloss.NewStyle().
			Background(bg).
			Foreground(statGlyphColor(settings, glyph, color, renderer)).
			Bold(statGlyphBold(glyph)).
			Render(glyph)
		if spacing > 0 {
			cell += lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", spacing))
		}
		out = append(out, cell)
	}
	return strings.Join(out, "")
}

// graphGlyphs is the glyph ladder, shortest to tallest. Every sparkline
// style except braille uses the same eight block heights — what tells wave,
// blocks and bars apart is how the series is drawn (smoothed, raw, spaced),
// not the glyphs. Wave used to have its own jagged 14-glyph list that
// wasn't monotonic, so a bigger value could draw shorter than a smaller one.
func graphGlyphs(settings appSettings) []string {
	if settings.GraphStyle == graphStyleBraille {
		return []string{"⣀", "⣤", "⣶", "⣿"}
	}
	return []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}
}

// brailleDotBits maps each dot's position in a Unicode braille cell's 2x4
// dot matrix to its bit in the U+2800 block's encoding — column 0 (left
// half) uses dots 1/2/3/7, column 1 (right half) uses dots 4/5/6/8, row 0
// is the top of the cell and row 3 the bottom.
var brailleDotBits = [2][4]int{
	{0x01, 0x02, 0x04, 0x40},
	{0x08, 0x10, 0x20, 0x80},
}

// brailleLevel quantizes value/maxValue into one of the 4 dot-height
// levels a single braille half-column can represent (independent of
// graphGlyphs' own level count, which graphStyleBraille only still uses
// for the single static/fallback glyph case — see graphGlyphs).
func brailleLevel(value, maxValue float64) int {
	if maxValue <= 0 {
		return 0
	}
	return clamp(int(value/maxValue*4)+1, 1, 4)
}

// brailleColumnBits returns the bitmask for filling col's half-column from
// the bottom up to level dots tall (level 0 leaves it empty) — this is
// what makes each half-column read as a small filled bar rather than a
// single floating dot.
func brailleColumnBits(col, level int) int {
	if level <= 0 {
		return 0
	}
	bits := 0
	for row := 4 - level; row < 4; row++ {
		bits |= brailleDotBits[col][row]
	}
	return bits
}

// brailleLevelColor maps a half-column's dot level (1-4) straight to a
// palette step — green/yellow/orange/red, one per level, not a continuous
// blend: 1 dot lit reads as "quiet" and should look unambiguously green
// regardless of exactly how far into that quarter of the scale it sits,
// the same way one dot vs. two is a step change, not a gradient. The four
// levels are the four quarters of full scale, so this is just
// graphHeatColor's own palette at braille's resolution — every other
// style grades the same way.
func brailleLevelColor(level int) lipgloss.Color {
	return graphHeatColor(float64(clamp(level, 1, 4)-1) / 3)
}

// renderBrailleGraph draws values as a true 2x4-dot braille sparkline:
// each of the cols output columns packs two samples (left/right
// half-column) at up to 4 vertical dot levels each — real sub-character
// resolution, unlike every other graph style's one-glyph-per-sample
// lookup. Up to cols*2 of the most recent values are used; any columns
// left over once values runs out are rendered as empty/dimmed cells,
// matching dashboardSpark's existing "no data yet" convention. A cell's
// color comes from whichever of its two packed values produced the taller
// dot level — the dot count itself is already the "how much" signal, so
// color rides on that same level rather than a separately-computed heat
// value that could disagree with it — routed through graphHeatColorFor so
// braille honours settings.GraphColor's Metric/Mono modes exactly like
// every other style does.
func renderBrailleGraph(renderer tideui.Renderer, settings appSettings, values []float64, maxValue float64, color lipgloss.Color, cols int, bg lipgloss.Color) string {
	cols = max(1, cols)
	flat := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed).Render(string(rune(0x2800)))
	if maxValue <= 0 || len(values) == 0 {
		return strings.Repeat(flat, cols)
	}
	slots := cols * 2
	if len(values) > slots {
		values = values[len(values)-slots:]
	}
	drawnCols := (len(values) + 1) / 2

	var b strings.Builder
	for c := 0; c < drawnCols; c++ {
		bits := 0
		level := 0
		if li := c * 2; li < len(values) {
			l := brailleLevel(values[li], maxValue)
			bits |= brailleColumnBits(0, l)
			level = l
		}
		if ri := c*2 + 1; ri < len(values) {
			l := brailleLevel(values[ri], maxValue)
			bits |= brailleColumnBits(1, l)
			if l > level {
				level = l
			}
		}
		cell := string(rune(0x2800 + bits))
		cellColor := graphHeatColorFor(settings, float64(clamp(level, 1, 4)-1)/3, color, renderer)
		b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(cellColor).Render(cell))
	}
	for c := drawnCols; c < cols; c++ {
		b.WriteString(flat)
	}
	return b.String()
}

// graphGlyphSpacing is how many blank, background-colored columns follow
// every glyph a graph style draws — 0 for every style except bars, which
// is otherwise identical to blocks (same 8-level glyph set) but reads as
// a spaced-out bar chart instead of an unbroken sparkline.
func graphGlyphSpacing(settings appSettings) int {
	if settings.GraphStyle == graphStyleBars {
		return 1
	}
	return 0
}

func staticGraphGlyph(settings appSettings, level int) string {
	glyphs := graphGlyphs(settings)
	return glyphs[clamp(level, 1, len(glyphs))-1]
}

func styleGraphGlyphs(renderer tideui.Renderer, settings appSettings, graph string, _ int, color lipgloss.Color) string {
	bg := renderer.Styles.Theme.Bg
	spacing := graphGlyphSpacing(settings)
	var out []string
	for _, glyph := range graph {
		glyph := string(glyph)
		cell := lipgloss.NewStyle().
			Background(bg).
			Foreground(statGlyphColor(settings, glyph, color, renderer)).
			Bold(statGlyphBold(glyph)).
			Render(glyph)
		if spacing > 0 {
			cell += lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", spacing))
		}
		out = append(out, cell)
	}
	return strings.Join(out, "")
}

func graphLevel(settings appSettings, graph statGraph) int {
	if len(graph.values) == 0 || graph.maxValue <= 0 {
		return clamp(graph.fallbackLevel, 1, len(graphGlyphs(settings)))
	}
	return graphValueLevel(settings, graph.values[len(graph.values)-1], graph.maxValue)
}

func graphValueLevel(settings appSettings, value, maxValue float64) int {
	if maxValue <= 0 {
		return 1
	}
	glyphs := graphGlyphs(settings)
	level := int(value/maxValue*float64(len(glyphs)-1)) + 1
	return clamp(level, 1, len(glyphs))
}

// heatColorFrom blends a metric's own "cold" identity color (t=0)
// through yellow (t=0.5) and orange (t=0.7) to red (t>=0.9, flat
// beyond) — so every metric keeps a distinct baseline color instead of
// every graph converging on one shared green start, while still
// escalating to the same universal "red = trouble" signal as it heats
// up. Used by both the Dashboard's absolute-percentage graders and the
// single-container Stats pane's statHeatColor/statGlyphColor (which
// blend from the per-metric color those already receive, rather than
// discarding it the way their old fixed green-based palette did).
func heatColorFrom(base lipgloss.Color, t float64) lipgloss.Color {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	stops := []struct {
		at  float64
		hex string
	}{
		{0.0, string(base)},
		{0.5, string(activePalette.Warn)},
		{0.7, string(activePalette.Warn)},
		{0.9, string(activePalette.Bad)},
	}
	if t <= stops[0].at {
		return base
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].at || i == len(stops)-1 {
			from, err1 := colorful.Hex(stops[i-1].hex)
			to, err2 := colorful.Hex(stops[i].hex)
			if err1 != nil || err2 != nil {
				return base
			}
			span := stops[i].at - stops[i-1].at
			frac := 1.0
			if span > 0 {
				frac = (t - stops[i-1].at) / span
			}
			if frac > 1 {
				frac = 1
			}
			return lipgloss.Color(from.BlendRgb(to, frac).Hex())
		}
	}
	return activePalette.Bad
}

func statHeatColor(settings appSettings, level int, color lipgloss.Color, renderer tideui.Renderer) lipgloss.Color {
	switch settings.GraphColor {
	case graphColorMetric:
		return color
	case graphColorMono:
		return renderer.Styles.Theme.Dimmed
	}
	const levels = 8
	return heatColorFrom(color, float64(clamp(level, 1, levels)-1)/float64(levels-1))
}

// graphHeatColors is the shared sparkline palette: green, yellow, orange,
// red — one discrete step per quarter of full scale, not a continuous
// blend. Every graph style uses it, so a glyph drawn a quarter of the way
// up reads the same unambiguous green whether it's a braille dot, a block
// or a wave, instead of each metric starting from its own identity hue
// and heating along a different ramp.
var graphHeatColors = [4]lipgloss.Color{activePalette.OK, activePalette.Warn, activePalette.Warn, activePalette.Bad}

// graphHeatColor picks the palette step for t, a glyph's height as a
// fraction of full scale. The boundaries are the quarters, so the braille
// renderer's four dot levels (t = 0, 1/3, 2/3, 1) land on exactly one
// color each, and the eight-tall block glyphs pair up two per step.
func graphHeatColor(t float64) lipgloss.Color {
	return graphHeatColors[clamp(int(t*4), 0, 3)]
}

// graphGlyphHeight is how tall each sparkline glyph actually draws, as a
// fraction of a full cell. Color keys off the drawn glyph's height rather
// than a sample's index in the series, so the color always agrees with
// what the glyph looks like whatever ladder or style produced it.
var graphGlyphHeight = map[string]float64{
	"▁": 0.0 / 7, "▂": 1.0 / 7, "▃": 2.0 / 7, "▄": 3.0 / 7,
	"▅": 4.0 / 7, "▆": 5.0 / 7, "▇": 6.0 / 7, "█": 7.0 / 7,
	"⣀": 0.0 / 3, "⣤": 1.0 / 3, "⣶": 2.0 / 3, "⣿": 3.0 / 3,
}

// graphHeatColorFor applies settings.GraphColor to a height fraction:
// Metric pins everything to the row's own identity color, Mono dims it
// away entirely, and the default Gradient grades it through
// graphHeatColors. Every sparkline style routes its per-cell color
// through here, so all four styles honour the setting identically.
func graphHeatColorFor(settings appSettings, t float64, color lipgloss.Color, renderer tideui.Renderer) lipgloss.Color {
	switch settings.GraphColor {
	case graphColorMetric:
		return color
	case graphColorMono:
		return renderer.Styles.Theme.Dimmed
	}
	return graphHeatColor(t)
}

func statGlyphColor(settings appSettings, glyph string, color lipgloss.Color, renderer tideui.Renderer) lipgloss.Color {
	height, ok := graphGlyphHeight[glyph]
	if !ok {
		return activePalette.Muted
	}
	return graphHeatColorFor(settings, height, color, renderer)
}

func statGlyphBold(glyph string) bool {
	return glyph == "▅" || glyph == "▆" || glyph == "▇" || glyph == "█"
}

func floatDelta(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	return values[len(values)-1] - values[len(values)-2]
}

func uintDelta(values []uint64) int64 {
	if len(values) < 2 {
		return 0
	}
	current := values[len(values)-1]
	previous := values[len(values)-2]
	if current >= previous {
		return int64(current - previous)
	}
	return -int64(previous - current)
}

func formatPercentDelta(delta float64) string {
	if delta == 0 {
		return ""
	}
	if delta > 0 {
		return fmt.Sprintf("↗ %.1f%%", delta)
	}
	return fmt.Sprintf("↘ %.1f%%", -delta)
}

func formatByteDelta(delta int64) string {
	if delta == 0 {
		return ""
	}
	if delta > 0 {
		return "↗ +" + formatBytes(uint64(delta))
	}
	return "↘ -" + formatBytes(uint64(-delta))
}

func formatCountDelta(delta int64) string {
	if delta == 0 {
		return ""
	}
	if delta > 0 {
		return fmt.Sprintf("↗ +%d", delta)
	}
	return fmt.Sprintf("↘ %d", delta)
}

func formatCPU(stats *domain.ContainerStats) string {
	if stats == nil {
		return "pending stats"
	}
	return fmt.Sprintf("%.1f%%", stats.CPUPercent)
}

func formatMemoryStats(stats *domain.ContainerStats) string {
	if stats == nil {
		return "pending stats"
	}
	if stats.MemoryLimit == 0 {
		return formatBytes(stats.MemoryUsage)
	}
	return formatBytes(stats.MemoryUsage) + " / " + formatBytes(stats.MemoryLimit)
}

func formatPIDs(stats *domain.ContainerStats) string {
	if stats == nil {
		return "pending stats"
	}
	return fmt.Sprintf("%d", stats.PIDs)
}

// formatPIDCount is formatPIDs' uintStatGraph-compatible counterpart — a
// bare count (no "pending stats" case, since it's only ever called with a
// real historical peak, never a possibly-nil live sample).
func formatPIDCount(value uint64) string {
	return fmt.Sprintf("%d", value)
}

func formatStatsAge(read time.Time) string {
	if read.IsZero() {
		return "just now"
	}
	age := time.Since(read).Round(time.Second)
	if age < time.Second {
		return "just now"
	}
	return age.String() + " ago"
}

func restartLevel(count int) int {
	switch {
	case count <= 0:
		return 1
	case count < 3:
		return 4
	case count < 6:
		return 6
	default:
		return 12
	}
}

func restartColor(count int) lipgloss.Color {
	if count >= 5 {
		return activePalette.Bad
	}
	if count > 0 {
		return activePalette.Warn
	}
	return activePalette.OK
}

// restartsRowSettings forces the Restarts row's own color resolution
// (statHeatColor/statGlyphColor's graphColorMetric branch) instead of
// their default heatColorFrom blend, unless the user has chosen Mono
// (which still applies normally). restartColor already returns a
// correct, final green/yellow/red verdict for the current count;
// blending it further via heatColorFrom using restartLevel — a level
// picked only to vary the glyph's *shape* for visual interest, not
// calibrated to restartColor's own 0/1-4/5+ bands — would distort it
// (e.g. a count of 4, which restartColor correctly calls yellow, maps
// to a restartLevel high enough to blend mostly into orange). Passing
// this settings copy into renderStatRow keeps both the glyph and the
// suffix number exactly at restartColor's own verdict.
func restartsRowSettings(settings appSettings) appSettings {
	if settings.GraphColor != graphColorMono {
		settings.GraphColor = graphColorMetric
	}
	return settings
}

// uptimeText shows how long a container has existed, but only while it is
// running; a stopped container has no uptime to report.
func uptimeText(ctr domain.Container) string {
	if !ctr.IsRunning() {
		return "-"
	}
	return formatDuration(ctr.Created)
}

func uptimeLevel(created time.Time) int {
	if created.IsZero() {
		return 1
	}
	age := time.Since(created)
	switch {
	case age < time.Hour:
		return 1
	case age < 24*time.Hour:
		return 4
	case age < 7*24*time.Hour:
		return 6
	default:
		return 12
	}
}

// uptimeColor is the Uptime row's suffix color, used instead of the
// generic graph-level-derived one (see renderStatRowSuffixColor).
// uptimeLevel intentionally returns a *higher* level the *older* a
// container is (so a stable container gets a taller decorative glyph),
// but that would be the wrong direction for a health color — a
// long-stable container would render hot/red. The real signal for
// Uptime is freshness: a container that (re)started moments ago is the
// suspicious state, not one that's been running for days.
func uptimeColor(created time.Time) lipgloss.Color {
	if created.IsZero() {
		return activePalette.Muted
	}
	switch age := time.Since(created); {
	case age < 5*time.Minute:
		return activePalette.Bad
	case age < time.Hour:
		return activePalette.Warn
	default:
		return activePalette.Alt2
	}
}

type problemRow struct {
	id        domain.ResourceID
	severity  string
	name      string
	detail    string
	container domain.Container
}

func (m Model) problemSelected(index int, problem problemRow) bool {
	if m.focus == paneActivity && m.mode == activityProblems {
		return index == m.problemCursor
	}
	return m.selectedID == problem.id
}

// renderProblemsSplit renders the Problems pane: the problem list on top,
// plus a lower block showing problemInsight's
// rule-based guidance for whichever row is currently selected — tracking
// problemSelected's own notion of "current" exactly, so the insight always
// matches the highlighted row.
func (m Model) renderProblemsSplit(renderer tideui.Renderer) (string, int) {
	problems := m.snapshotProblems()
	width := m.centerPaneWidth() - 2
	if width < 20 {
		width = 20
	}
	if len(problems) == 0 {
		return renderer.Styles.DetailMeta.Render("No container problems detected."), width
	}

	// The summary line must be padded to width itself (not left to whatever
	// composites this pane's content): every problem row below it goes
	// through RenderRow, which fills the full width internally, but this
	// line previously didn't — leaving it short. Composited against a full-
	// width neighbor (namely the first/selected row's own ItemSelected
	// background), the short line's unpadded tail picked up that
	// neighboring row's background color instead of its own, showing up as
	// a stray colored box sitting half over the header line. Width(width)
	// makes this line self-contained the same way every RenderRow-built
	// line already is.
	listLines := make([]string, 0, len(problems)+1)
	listLines = append(listLines, padPlainLine(renderer.Styles.DetailMeta, fmt.Sprintf("%d problem(s) found", len(problems)), width))
	for i, problem := range problems {
		selected := m.problemSelected(i, problem)
		muted := problem.severity == "warn"
		color := severityColor(problem.severity)
		baseFg := rowForeground(renderer, selected, muted)
		listLines = append(listLines, renderer.RenderRow(tideui.Row{
			Prefix:   healthSpan(problem.severity, color, baseFg) + "  ",
			Text:     problem.name,
			Suffix:   healthSpan(problem.detail, color, baseFg),
			Selected: selected,
			Muted:    muted,
		}, width))
	}
	if m.focus == paneActivity {
		listLines = windowProblemRows(listLines, m.problemCursor, max(1, m.problemsListRows()))
	}
	list := strings.Join(listLines, "\n")

	current := m.currentProblem(problems)
	if current == nil {
		return list, width
	}

	divider := renderer.Styles.DetailMeta.Render(strings.Repeat("─", width))
	insight := m.renderProblemInsight(renderer, *current, width)

	return lipgloss.JoinVertical(lipgloss.Left, list, divider, insight), width
}

// windowProblemRows keeps listLines' summary header pinned and windows the
// problem rows below it so the row at cursor stays visible. The list used to
// be truncated from the top, so a cursor past the visible rows highlighted
// nothing and Enter acted on an off-screen problem.
func windowProblemRows(listLines []string, cursor, limit int) []string {
	if limit < 1 || len(listLines) <= limit {
		return listLines
	}
	rows := listLines[1:]
	visible := max(1, limit-1)
	start, end := visibleRange(len(rows), cursor, visible)
	return append([]string{listLines[0]}, rows[start:end]...)
}

// renderProblemInsight renders the insight block's body for row: the
// AI result/error/in-flight state when one belongs to row specifically
// (aiAnalysisFor == row.id — never a stale result left over from a row the
// cursor has since moved away from), falling back to problemInsight's
// plain rule-based text otherwise. An active AI state gets its own colored
// heading line ("AI Analysis" in the theme's accent color, "AI analysis
// failed" in its error color) so it reads as a distinct, deliberate result
// rather than blending into the rule-based text.
//
// Color is applied with foregroundSpan only to the heading, and only after
// wrapInsightText has already finished wrapping/truncating the body as
// plain text — never embedded into text before it goes through wrapping.
// wrapInsightText measures width in runes; ANSI escape sequences embedded
// beforehand inflate that count and corrupt the wrap, the exact bug fixed
// earlier in the About screen's ship animation (see about_ship.go).
// Every return path below wraps its final joined lines in
// DetailBody.Width(width).Render(...) rather than a bare .Render(...) —
// the same fix renderProblemsSplit's summary line needed (see its own
// doc comment). heading here is built via foregroundSpan, which embeds
// its own short-lived ANSI codes and is *not* itself padded to width;
// joined with wrapInsightText's already-width-padded body lines and
// handed to lipgloss.JoinVertical (in renderProblemsSplit) alongside the
// full-width list/divider blocks, an unpadded heading line got stretched
// to match by JoinVertical's own plain, unstyled space-padding — the
// exact same stray-background-box bug, just on the "Analyzing with AI…"/
// "AI Analysis"/"AI analysis failed" heading instead of the problem
// count. Width(width) makes every line this function returns
// self-contained instead of depending on a caller to pad it correctly.
func (m Model) renderProblemInsight(renderer tideui.Renderer, row problemRow, width int) string {
	if m.aiAnalysisFor != row.id {
		lines := wrapInsightText(problemInsight(row), width, m.problemsInsightRows())
		return renderer.Styles.DetailBody.Width(width).Render(strings.Join(lines, "\n"))
	}

	baseFg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
	switch {
	case m.aiAnalyzing:
		heading := foregroundSpan("Analyzing with AI…", renderer.Styles.Theme.Dimmed, baseFg, false)
		return renderer.Styles.DetailBody.Width(width).Render(heading)
	case m.aiAnalysisErr != nil:
		heading := foregroundSpan("AI analysis failed", renderer.Styles.Theme.Error, baseFg, true)
		body := wrapInsightText(m.aiAnalysisErr.Error(), width, max(1, m.problemsInsightRows()-1))
		lines := append([]string{heading}, body...)
		return renderer.Styles.DetailBody.Width(width).Render(strings.Join(lines, "\n"))
	case m.aiAnalysis != "":
		heading := foregroundSpan("AI Analysis", renderer.Styles.Theme.BorderFocus, baseFg, true)
		body := wrapInsightText(m.aiAnalysis, width, max(1, m.problemsInsightRows()-1))
		lines := append([]string{heading}, body...)
		return renderer.Styles.DetailBody.Width(width).Render(strings.Join(lines, "\n"))
	default:
		lines := wrapInsightText(problemInsight(row), width, m.problemsInsightRows())
		return renderer.Styles.DetailBody.Width(width).Render(strings.Join(lines, "\n"))
	}
}

// currentProblem finds the problem row that renderProblemsSplit's insight
// block should describe — problemSelected's own selection notion, just
// returning the row itself instead of a per-index bool: the cursor when the
// Problems pane is focused, otherwise whichever row matches the tree's own
// selection, falling back to the top row so the insight block is never
// blank just because nothing happens to be selected yet.
func (m Model) currentProblem(problems []problemRow) *problemRow {
	if len(problems) == 0 {
		return nil
	}
	if m.focus == paneActivity && m.mode == activityProblems {
		idx := clamp(m.problemCursor, 0, len(problems)-1)
		return &problems[idx]
	}
	for i := range problems {
		if problems[i].id == m.selectedID {
			return &problems[i]
		}
	}
	return &problems[0]
}

// wrapInsightText word-wraps text to width and, if that overflows
// maxLines, truncates to exactly maxLines with a trailing ellipsis instead
// of silently cutting a sentence off mid-word with no sign anything was
// omitted — the truncation itself lands on a word boundary (dropping whole
// trailing words from the last line until "<line> …" fits), not a hard
// character cut, so a shortened suggestion still reads as a sentence
// fragment rather than garbled text.
func wrapInsightText(text string, width, maxLines int) []string {
	lines := strings.Split(lipgloss.NewStyle().Width(width).Render(text), "\n")
	if maxLines <= 0 || len(lines) <= maxLines {
		return lines
	}
	lines = lines[:maxLines]
	const ellipsis = "…"
	last := strings.TrimRight(lines[maxLines-1], " ")
	for len([]rune(last))+len([]rune(" "+ellipsis)) > width {
		idx := strings.LastIndex(last, " ")
		if idx < 0 {
			break
		}
		last = strings.TrimRight(last[:idx], " ")
	}
	last += " " + ellipsis
	if pad := width - len([]rune(last)); pad > 0 {
		last += strings.Repeat(" ", pad)
	}
	lines[maxLines-1] = last
	return lines
}

func (m Model) snapshotProblems() []problemRow {
	var problems []problemRow
	for _, ctr := range m.snapshotContainers() {
		name := ctr.DisplayName()
		switch {
		case ctr.Health == domain.HealthUnhealthy:
			problems = append(problems, problemRow{id: ctr.ID, severity: "crit", name: name, detail: "unhealthy", container: ctr})
		case ctr.Restarting || ctr.State == domain.StateRestarting:
			detail := "restarting"
			if ctr.RestartCount > 0 {
				detail = fmt.Sprintf("restarting (%d restarts)", ctr.RestartCount)
			}
			problems = append(problems, problemRow{id: ctr.ID, severity: "crit", name: name, detail: detail, container: ctr})
		case ctr.State == domain.StateDead:
			problems = append(problems, problemRow{id: ctr.ID, severity: "crit", name: name, detail: "dead", container: ctr})
		case ctr.RestartCount >= 5:
			problems = append(problems, problemRow{id: ctr.ID, severity: "warn", name: name, detail: fmt.Sprintf("%d restarts", ctr.RestartCount), container: ctr})
		case ctr.State == domain.StateStopped || ctr.State == domain.StateExited:
			problems = append(problems, problemRow{id: ctr.ID, severity: "warn", name: name, detail: string(ctr.State), container: ctr})
		case ctr.Health == domain.HealthUnknown:
			problems = append(problems, problemRow{id: ctr.ID, severity: "warn", name: name, detail: "health unknown", container: ctr})
		case ctr.Compose.Project == "" && hasPublicPorts(ctr):
			problems = append(problems, problemRow{id: ctr.ID, severity: "warn", name: name, detail: "public ports", container: ctr})
		}
	}
	sort.SliceStable(problems, func(i, j int) bool {
		if severityRank(problems[i].severity) != severityRank(problems[j].severity) {
			return severityRank(problems[i].severity) < severityRank(problems[j].severity)
		}
		return problems[i].name < problems[j].name
	})
	return problems
}

func hasPublicPorts(ctr domain.Container) bool {
	for _, port := range ctr.Ports {
		if port.Public > 0 {
			return true
		}
	}
	return false
}

func severityRank(severity string) int {
	switch severity {
	case "crit":
		return 0
	case "warn":
		return 1
	default:
		return 2
	}
}

// problemInsight is the rule-based, no-network baseline explanation for a
// problem row — synthesized purely from data whatthedock already has about
// the container (state, health, restart count, ports), so it updates
// instantly as the selection moves with no latency or cost. Mirrors
// snapshotProblems' own classification exactly so the insight text always
// matches the reason the row is listed in the first place.
func problemInsight(row problemRow) string {
	ctr := row.container
	name := row.name
	switch {
	case ctr.Health == domain.HealthUnhealthy:
		return name + " is failing its Docker health check. The health check command itself usually reveals more than the container's own logs — check what it runs and try it manually inside the container."
	case ctr.Restarting || ctr.State == domain.StateRestarting:
		if ctr.RestartCount > 0 {
			return fmt.Sprintf("%s has restarted %d times. This is almost always a crash loop — check its logs (l) for the error right before each restart, not just the latest one.", name, ctr.RestartCount)
		}
		return name + " is restarting. Check its logs (l) for the error that's causing it to exit."
	case ctr.State == domain.StateDead:
		return name + " is in Docker's \"dead\" state — the container failed to clean up properly, often after a host or daemon issue. Removing and recreating it is usually the only fix; check its logs first if you need to know why."
	case ctr.RestartCount >= 5:
		return fmt.Sprintf("%s has restarted %d times even though it's currently up. Worth checking its logs (l) for intermittent errors even though it looks healthy right now.", name, ctr.RestartCount)
	case ctr.State == domain.StateStopped || ctr.State == domain.StateExited:
		reason := "stopped"
		if strings.TrimSpace(ctr.Status) != "" {
			reason = ctr.Status
		}
		return fmt.Sprintf("%s is not running (%s). If this wasn't intentional, check its logs (l) for the exit reason, or its restart policy (%s) if you expected Docker to bring it back on its own.", name, reason, emptyAs(ctr.RestartPolicy, "no"))
	case ctr.Health == domain.HealthUnknown:
		return name + " has a health check configured but hasn't reported a status yet — usually just means it's still starting (the check's start period hasn't elapsed), but worth a second look if it stays this way."
	case ctr.Compose.Project == "" && hasPublicPorts(ctr):
		return name + " is a standalone container publishing ports to the host. Not necessarily wrong, but confirm this is intentional — standalone containers with public ports are easy to lose track of outside a Compose stack."
	default:
		return "No specific guidance for this problem yet."
	}
}

func (m Model) snapshotContainers() []domain.Container {
	var containers []domain.Container
	for _, project := range m.snapshot.Projects {
		for _, service := range project.Services {
			containers = append(containers, service.Containers...)
		}
	}
	containers = append(containers, m.snapshot.Standalone...)
	return containers
}

// dashboardSummary is the Dashboard overlay's fleet-wide rollup — a
// "fleet summary" per the user's own framing, not real host-OS metrics
// (Docker's API doesn't expose those, and they wouldn't work uniformly
// across a local vs. SSH-tunneled remote system anyway). counts is keyed
// by statusGlyph(ctr), the exact same classification (and glyph/color set,
// via statusLegendEntries) already used everywhere else in this app —
// deliberately reused rather than reinvented, so the Dashboard's summary
// line never disagrees with the tree/Problems pane about what a container
// counts as.
type dashboardSummary struct {
	counts   map[string]int
	totalCPU float64
	memUsed  uint64
	// memLimit is the host's memory capacity, not a sum of per-container
	// limits: a container with no memory limit reports the *host's* total
	// as its limit, so summing across N containers counted the machine N
	// times over. The largest limit any container reports is the best
	// estimate of the real capacity available (a fleet where every
	// container is capped reports the biggest cap, an underestimate).
	memLimit             uint64
	netRxRate, netTxRate uint64
	// peakPressure is the single hottest signal anywhere in the fleet —
	// the max over running containers of that container's CPU% or (when it
	// has a memory limit) its memory-of-limit %. It drives the mood
	// strip's hue (dashboardMoodStrip): one number that answers "is
	// anything on fire" without averaging a real spike away.
	peakPressure float64
	// cpuCores is the host's online CPU count (max reported across
	// containers — they all run on the same host, so they agree; taking
	// the max just ignores any that reported 0/unknown). totalCPU is a sum
	// of per-core-normalized percentages, so cpuCores*100 is the fleet's
	// real capacity ceiling and the only thing that makes totalCPU
	// gaugeable. 0 means no container reported it.
	cpuCores float64
}

// fleetSummary computes dashboardSummary from whatever containers/history
// whatthedock already has in memory — no new Docker API call. CPU/memory/
// network aggregates only include containers whose history has actually
// received at least one sample yet (history.lastStats != nil); a
// container the Dashboard hasn't polled yet (this render, right after
// opening) simply doesn't contribute rather than counting as zero.
func (m Model) fleetSummary() dashboardSummary {
	summary := dashboardSummary{counts: map[string]int{}}
	for _, ctr := range m.snapshotContainers() {
		summary.counts[statusGlyph(ctr)]++
		if !ctr.IsRunning() {
			continue
		}
		history := m.statsHistory[ctr.ID]
		if history.lastStats == nil {
			continue
		}
		summary.totalCPU += history.lastStats.CPUPercent
		summary.cpuCores = math.Max(summary.cpuCores, history.lastStats.CPUCores)
		summary.memUsed += history.lastStats.MemoryUsage
		summary.memLimit = maxUint(summary.memLimit, history.lastStats.MemoryLimit)
		pressure := history.lastStats.CPUPercent
		if history.lastStats.MemoryLimit > 0 {
			pressure = math.Max(pressure, float64(history.lastStats.MemoryUsage)/float64(history.lastStats.MemoryLimit)*100)
		}
		summary.peakPressure = math.Max(summary.peakPressure, pressure)
		if len(history.NetworkRx) > 0 {
			summary.netRxRate += history.NetworkRx[len(history.NetworkRx)-1]
		}
		if len(history.NetworkTx) > 0 {
			summary.netTxRate += history.NetworkTx[len(history.NetworkTx)-1]
		}
	}
	return summary
}

type inspectorRowKind int

const (
	inspectorRowSection inspectorRowKind = iota
	inspectorRowTitle
	inspectorRowField
)

// inspectorRow is one logical row of the Inspector pane's detail list —
// not necessarily one screen line: a field row's value can itself contain
// literal newlines (see the Env/Labels fields below), which splits into
// several screen lines sharing one inspectorRow. display is what the
// inline pane shows (width-truncated at render time); value is the full
// underlying value used for copy and the Enter expand/select overlay —
// the same string as display for every field except Env/Labels, where
// display is deliberately capped (see inspectorRows).
type inspectorRow struct {
	kind    inspectorRowKind
	text    string // section header / title text; kind != inspectorRowField
	label   string
	display string
	value   string
	suffix  string
	color   lipgloss.Color
	// valueKind names the recognizable shape of this field's value — "kv"
	// (Env/Labels: "KEY=VALUE" lines), "path" (Config), "mounts"
	// ("source -> dest" lines), "ports" ("N -> N/proto" lists), "digest"
	// (Image ID: "sha256:…"), "image" (Image: "repo/name:tag" or
	// "repo/name@sha256:…"), or "" for fields with nothing structured to
	// recognize (Status, Uptime, Restart, names, …), which keep their
	// existing single-color treatment. Drives inspectorValueTokenKinds,
	// shared by this pane's inline rendering and the Enter overlay so the
	// same coloring appears in both places.
	valueKind string
	// restartPolicy marks the one field whose Enter action is a picker
	// (overlayRestartPolicy) rather than the read-only value viewer
	// (openInspectorDetail). Set only on the Runtime > Restart field.
	restartPolicy bool
	// resourceLimit marks a Limits field whose Enter action is the resource
	// editor (overlayResourceLimit): "cpu" or "memory", or "" for any other
	// field.
	resourceLimit string
}

// inspectorRows builds the Inspector pane's row list for the selected
// container — the single source of truth renderInspector, the row-cursor
// logic in model.go, and the copy/expand overlay in inspector_detail.go
// all consume, so they can never drift out of sync the way copyRows()
// (openCopyOverlay's separately-built field list) has from this pane's
// own visible order.
func (m Model) inspectorRows() []inspectorRow {
	if m.selected == nil {
		return nil
	}
	ctr := *m.selected
	var rows []inspectorRow
	addTitle := func(text string) { rows = append(rows, inspectorRow{kind: inspectorRowTitle, text: text}) }
	addSection := func(text string) { rows = append(rows, inspectorRow{kind: inspectorRowSection, text: text}) }
	addField := func(label, value, suffix string, color lipgloss.Color, valueKind string) {
		rows = append(rows, inspectorRow{kind: inspectorRowField, label: label, display: value, value: value, suffix: suffix, color: color, valueKind: valueKind})
	}
	// addFieldFull is addField for a value whose inline display is capped —
	// formatList/formatMap (Env/Labels, below) silently drop entries past
	// their limit and splice in a "... N more" line, so today's value is
	// already truncated. display keeps that capped string (what the pane
	// shows inline); value is a separate, uncapped recompute, so copy and
	// the Enter overlay actually surface every entry, not just the first
	// several.
	addFieldFull := func(label, display, value, suffix string, color lipgloss.Color, valueKind string) {
		rows = append(rows, inspectorRow{kind: inspectorRowField, label: label, display: display, value: value, suffix: suffix, color: color, valueKind: valueKind})
	}

	addTitle(containerTitle(ctr))
	addSection("Runtime")
	addField("Status", inspectorStatusText(ctr), "", inspectorStatusColor(ctr), "")
	addField("Uptime", uptimeText(ctr), "", activePalette.Muted, "")
	// The Restart field is the entry point for changing the policy: its
	// Enter opens overlayRestartPolicy instead of the read-only viewer
	// (handleKey's enter case), and the "enter" suffix is the inline hint.
	rows = append(rows, inspectorRow{kind: inspectorRowField, label: "Restart", display: ctr.RestartPolicy, value: ctr.RestartPolicy, suffix: "enter", restartPolicy: true})
	addField("Restarts", fmt.Sprintf("%d", ctr.RestartCount), "", restartCountColor(ctr.RestartCount), "")

	addSection("Limits")
	rows = append(rows, inspectorRow{kind: inspectorRowField, label: "CPU", display: formatNanoCPUs(ctr.NanoCPUs), value: formatNanoCPUs(ctr.NanoCPUs), suffix: "enter", resourceLimit: "cpu"})
	rows = append(rows, inspectorRow{kind: inspectorRowField, label: "Memory", display: formatMemoryBytes(ctr.MemoryBytes), value: formatMemoryBytes(ctr.MemoryBytes), suffix: "enter", resourceLimit: "memory"})

	addSection("Image")
	addField("Image", ctr.Image, "c", activePalette.Info, "image")
	addFieldFull("Image ID", short(ctr.ImageID, 20), ctr.ImageID, "c", activePalette.Muted, "digest")

	if ctr.Compose.Project != "" {
		addSection("Compose")
		addField("Stack", ctr.Compose.Project, "c", activePalette.OK, "")
		addField("Service", ctr.Compose.Service, "c", activePalette.OK, "")
		addField("Number", ctr.Compose.ContainerNumber, "c", activePalette.Muted, "")
		addField("Config", ctr.Compose.ConfigFiles, "c/o", activePalette.Muted, "path")
	}

	addSection("Network")
	addField("Ports", formatPorts(ctr.Ports), detailHint(len(ctr.Ports) > 0, true), activePalette.Warn, "ports")
	addField("Networks", strings.Join(ctr.Networks, ", "), "", activePalette.Info, "")

	addSection("Files")
	addField("Mounts", formatMounts(ctr.Mounts), detailHint(len(ctr.Mounts) > 0, true), activePalette.Alt2, "mounts")

	addSection("Metadata")
	addFieldFull("Env", formatList(ctr.Env, 8), formatList(ctr.Env, len(ctr.Env)), "", activePalette.Muted, "kv")
	addFieldFull("Labels", formatMap(ctr.Labels, 8), formatMap(ctr.Labels, len(ctr.Labels)), detailHint(len(ctr.Labels) > 0, false), activePalette.Muted, "kv")
	if ctr.HealthCheck != nil {
		addField("Health", strings.Join(ctr.HealthCheck.Test, " "), "", inspectorStatusColor(ctr), "")
	}
	return rows
}

// inspectorTokenColor maps a value-token kind (from inspectorValueTokenKinds)
// to its foreground color — shared by this pane's inline rendering
// (styledInspectorValue) and the Enter overlay (inspectorTokenStyle,
// inspector_detail.go), so a label's key or a port number reads the same
// color in both places. "" (no recognized kind) returns "", telling the
// caller to keep the field's own single color instead.
func inspectorTokenColor(kind string) lipgloss.Color {
	switch kind {
	case "key":
		return activePalette.Info
	case "string":
		return activePalette.Warn
	case "path":
		return activePalette.Alt2
	case "num":
		return activePalette.OK
	case "proto":
		return activePalette.Muted
	case "digest":
		return activePalette.Warn
	case "tag":
		return activePalette.OK
	case "comment":
		return activePalette.Muted
	default:
		return ""
	}
}

// inspectorValueTokenKinds classifies each rune of a single display line
// by syntax kind, driven by which field it came from (fieldKind, an
// inspectorRow.valueKind) rather than sniffing the rendered text —
// Mounts/Ports/Env/Labels/Image/Image ID have known, fixed shapes, so
// this is a small set of per-field parsers, not a general-purpose
// scanner. Every rune is "" (no recognized kind) when fieldKind is
// unrecognized or the line doesn't match that field's expected shape.
func inspectorValueTokenKinds(fieldKind, line string) []string {
	runes := []rune(line)
	kinds := make([]string, len(runes))
	if strings.HasPrefix(line, "... ") && strings.HasSuffix(line, " more") {
		for i := range kinds {
			kinds[i] = "comment"
		}
		return kinds
	}
	switch fieldKind {
	case "kv":
		if i := strings.IndexByte(line, '='); i > 0 {
			keyEnd := len([]rune(line[:i]))
			for k := 0; k < keyEnd; k++ {
				kinds[k] = "key"
			}
			for k := keyEnd + 1; k < len(kinds); k++ {
				kinds[k] = "string"
			}
		}
	case "path":
		for i := range kinds {
			kinds[i] = "path"
		}
	case "mounts":
		if i := strings.Index(line, " -> "); i >= 0 {
			leftEnd := len([]rune(line[:i]))
			rightStart := leftEnd + 4
			for k := 0; k < leftEnd; k++ {
				kinds[k] = "path"
			}
			for k := rightStart; k < len(kinds); k++ {
				kinds[k] = "path"
			}
		} else {
			for i := range kinds {
				kinds[i] = "path"
			}
		}
	case "ports":
		markInspectorPortRunes(runes, kinds)
	case "digest":
		markInspectorDigestRunes(line, kinds)
	case "image":
		markInspectorImageRunes(line, kinds)
	}
	return kinds
}

// inspectorValueTokens is inspectorValueTokenKinds for a full, possibly
// multi-line value (Env/Labels join entries with literal "\n") — it
// tokenizes each line independently (a mounts/ports/kv field's shape
// applies per entry, not to the whole blob) and stitches the results
// back into one rune-indexed slice, for ripple.Options.StyleKey in the
// Enter overlay (inspector_detail.go), which indexes by offset into the
// whole document.
func inspectorValueTokens(fieldKind, value string) []string {
	runes := []rune(value)
	kinds := make([]string, len(runes))
	lineStart := 0
	for i := 0; i <= len(runes); i++ {
		if i == len(runes) || runes[i] == '\n' {
			copy(kinds[lineStart:i], inspectorValueTokenKinds(fieldKind, string(runes[lineStart:i])))
			lineStart = i + 1
		}
	}
	return kinds
}

func markInspectorPortRunes(runes []rune, kinds []string) {
	i := 0
	for i < len(runes) {
		if runes[i] >= '0' && runes[i] <= '9' {
			j := i
			for j < len(runes) && runes[j] >= '0' && runes[j] <= '9' {
				j++
			}
			for k := i; k < j; k++ {
				kinds[k] = "num"
			}
			i = j
			continue
		}
		if runes[i] == '/' {
			j := i + 1
			for j < len(runes) && runes[j] >= 'a' && runes[j] <= 'z' {
				j++
			}
			if j > i+1 {
				for k := i; k < j; k++ {
					kinds[k] = "proto"
				}
				i = j
				continue
			}
		}
		i++
	}
}

func markInspectorDigestRunes(line string, kinds []string) {
	const prefix = "sha256:"
	if strings.HasPrefix(line, prefix) {
		n := len([]rune(prefix))
		for i := 0; i < n && i < len(kinds); i++ {
			kinds[i] = "key"
		}
		for i := n; i < len(kinds); i++ {
			kinds[i] = "digest"
		}
		return
	}
	for i := range kinds {
		kinds[i] = "digest"
	}
}

func markInspectorImageRunes(line string, kinds []string) {
	if at := strings.LastIndexByte(line, '@'); at >= 0 {
		start := len([]rune(line[:at]))
		for i := start; i < len(kinds); i++ {
			kinds[i] = "digest"
		}
		return
	}
	if c := strings.LastIndexByte(line, ':'); c > 0 {
		start := len([]rune(line[:c]))
		tag := line[c+1:]
		if tag != "" && !strings.ContainsAny(tag, " /") {
			for i := start; i < len(kinds); i++ {
				kinds[i] = "tag"
			}
		}
	}
}

// styledInspectorValue renders one display line with per-token foreground
// coloring from inspectorValueTokenKinds(fieldKind, line) layered over
// plainFg — runs with no recognized kind keep the field's existing single
// color (plainFg), so a field with nothing to recognize (Status, a name,
// …) looks exactly as it did before this.
func styledInspectorValue(fieldKind, line string, plainFg, baseFg lipgloss.Color) string {
	runes := []rune(line)
	if len(runes) == 0 {
		return ""
	}
	kinds := inspectorValueTokenKinds(fieldKind, line)
	var b strings.Builder
	i := 0
	for i < len(runes) {
		j := i
		for j < len(runes) && kinds[j] == kinds[i] {
			j++
		}
		fg := plainFg
		if c := inspectorTokenColor(kinds[i]); c != "" {
			fg = c
		}
		b.WriteString(foregroundSpan(string(runes[i:j]), fg, baseFg, false))
		i = j
	}
	return b.String()
}

// currentInspectorFieldRow returns the field row under m.inspectorCursor,
// or false if the Inspector currently has none (no container selected).
func (m Model) currentInspectorFieldRow() (inspectorRow, bool) {
	rows := m.inspectorRows()
	if m.inspectorCursor < 0 || m.inspectorCursor >= len(rows) {
		return inspectorRow{}, false
	}
	row := rows[m.inspectorCursor]
	if row.kind == inspectorRowField {
		return row, true
	}
	return inspectorRow{}, false
}

// inspectorLineLayout returns, for each screen line renderInspector will
// produce from rows, which inspectorRows index owns that line. This depends
// only on how many "\n"-separated entries each field's display value splits
// into, not on any renderer, so it can run from handleKey's scroll-follow
// logic (model.go) as well as from renderInspector, without duplicating the
// split in two places.
func inspectorLineLayout(rows []inspectorRow) []int {
	var lineRow []int
	for index, row := range rows {
		if row.kind != inspectorRowField {
			lineRow = append(lineRow, index)
			continue
		}
		value := strings.TrimSpace(row.display)
		if value == "" {
			value = "none"
		}
		for range strings.Split(value, "\n") {
			lineRow = append(lineRow, index)
		}
	}
	return lineRow
}

func inspectorLabelWidth(rows []inspectorRow) int {
	width := 0
	for _, row := range rows {
		if row.kind != inspectorRowField {
			continue
		}
		if w := lipgloss.Width(row.label); w > width {
			width = w
		}
	}
	return max(1, width)
}

func (m Model) renderInspector(renderer tideui.Renderer) string {
	if m.selected == nil {
		return renderer.Styles.DetailMeta.Render("No container selected.")
	}
	width := max(12, m.rightPaneWidth()-2)
	rows := m.inspectorRows()
	labelWidth := inspectorLabelWidth(rows)

	var lines []string
	fieldOrdinal := -1
	for index, row := range rows {
		state := inspectorRowState{
			selected: index == m.inspectorCursor,
			alt:      index%2 == 1,
			focused:  m.focus == paneInspector,
		}
		switch row.kind {
		case inspectorRowTitle:
			lines = append(lines, renderInspectorTitleRow(renderer, width, row.text, state))
		case inspectorRowSection:
			lines = append(lines, renderInspectorSection(renderer, width, row.text, state))
		case inspectorRowField:
			fieldOrdinal++
			lines = append(lines, renderInspectorFieldRow(renderer, width, labelWidth, row, state)...)
		}
	}

	budget := max(1, m.inspectorVisibleRows()-m.paneActionStripRows(paneInspector))
	start := clamp(m.inspectorScroll, 0, max(0, len(lines)-budget))
	end := min(len(lines), start+budget)
	return m.withPaneActionStrip(renderer, paneInspector, width, strings.Join(lines[start:end], "\n"))
}

func renderInspectorSection(renderer tideui.Renderer, width int, title string, state inspectorRowState) string {
	style := renderer.Styles.DetailMeta.Copy().
		Foreground(renderer.Styles.Theme.Fg).
		Bold(true).
		Italic(false).
		Width(width)
	if state.selected {
		style = renderer.Styles.ItemSelected.Copy().Bold(true).Italic(false).Width(width)
	} else if state.alt {
		style = style.Background(stripedRowBackground(renderer, true, false))
	}
	return style.Render(inspectorRowMarker(state, renderer.Styles.Theme.BorderFocus) + strings.ToUpper(title))
}

func renderInspectorTitle(renderer tideui.Renderer, width int, title string) string {
	return renderInspectorTitleRow(renderer, width, title, inspectorRowState{})
}

func renderInspectorTitleRow(renderer tideui.Renderer, width int, title string, state inspectorRowState) string {
	style := renderer.Styles.DetailBody.Copy().
		Bold(true).
		Width(width)
	if state.selected {
		style = renderer.Styles.ItemSelected.Copy().Bold(true).Width(width)
	} else if state.alt {
		style = style.Background(stripedRowBackground(renderer, true, false))
	}
	return style.Render(inspectorRowMarker(state, renderer.Styles.Theme.BorderFocus) + title)
}

// inspectorRowState carries the two per-render visual states
// renderInspectorFieldRow needs beyond a plain field row: whether it's
// under the row cursor, and whether it falls on the "odd" side of the
// alternating-background stripe (computed from the field's ordinal among
// field rows, not its raw screen-line index, so a multi-line field like
// Labels keeps one consistent stripe color across all its lines).
type inspectorRowState struct {
	selected bool
	alt      bool
	focused  bool
}

func inspectorRowMarker(state inspectorRowState, markerFg lipgloss.Color) string {
	if state.selected && state.focused {
		return foregroundSpan("> ", markerFg, markerFg, true)
	}
	return "  "
}

// renderInspectorFieldRow renders one field row's screen lines. It
// deliberately does not use tideui's RenderRow/Row: that type's style
// pick (Item/ItemMuted/ItemSelected) has no fourth slot for "every other
// row, alternating" (layout.go), and its underlying alignRow truncates
// with an empty ellipsis argument — long values get hard-cut with no "…"
// at all. Neither is patchable here (tideui is an external, shared
// module), so this composes the row locally instead, reusing alignRow's
// exact width math (alignInspectorRow, below) with a real ellipsis.
func renderInspectorFieldRow(renderer tideui.Renderer, width, labelWidth int, row inspectorRow, state inspectorRowState) []string {
	value := strings.TrimSpace(row.display)
	muted := false
	suffix := row.suffix
	if value == "" {
		value = "none"
		muted = true
		suffix = ""
	}
	values := strings.Split(value, "\n")
	style := renderer.Styles.Item
	switch {
	case state.selected:
		style = renderer.Styles.ItemSelected
	case muted:
		style = renderer.Styles.ItemMuted.Copy().Background(stripedRowBackground(renderer, state.alt, false))
	case state.alt:
		style = renderer.Styles.Item.Copy().Background(stripedRowBackground(renderer, true, false))
	}
	baseFg := styleForeground(style, renderer.Styles.Theme.Fg)
	valueFg := renderer.Styles.Theme.Fg
	if row.color != "" {
		valueFg = row.color
	}
	if muted {
		valueFg = renderer.Styles.Theme.Dimmed
	}
	if state.selected {
		valueFg = baseFg
	}

	out := make([]string, 0, len(values))
	for i, line := range values {
		prefix := strings.Repeat(" ", labelWidth+3)
		rowSuffix := ""
		valueKind := row.valueKind
		if state.selected {
			valueKind = ""
		}
		if i == 0 {
			prefix = inspectorRowMarker(state, renderer.Styles.Theme.BorderFocus) +
				foregroundSpan(fmt.Sprintf("%-*s ", labelWidth, row.label), renderer.Styles.Theme.BorderFocus, baseFg, true)
			if suffix != "" {
				rowSuffix = foregroundSpan(suffix, renderer.Styles.Theme.Unread, baseFg, false)
			}
		}
		aligned := alignInspectorRow(prefix, styledInspectorValue(valueKind, line, valueFg, baseFg), rowSuffix, width)
		out = append(out, style.Width(width).Render(aligned))
	}
	return out
}

// alignInspectorRow lays out prefix+text+suffix left-to-right within
// width exactly like tideui's own (unexported) alignRow — truncating
// prefix first, then suffix, then text — except text is truncated with a
// real "…" instead of alignRow's bare cut.
func alignInspectorRow(prefix, text, suffix string, width int) string {
	if width <= 0 {
		return ""
	}
	prefix = ansi.Truncate(prefix, width, "")
	remaining := max(0, width-lipgloss.Width(prefix))

	suffixBudget := remaining
	if suffix != "" {
		suffixBudget = max(0, remaining-1)
	}
	suffix = ansi.Truncate(suffix, suffixBudget, "")
	suffixWidth := lipgloss.Width(suffix)

	gap := 0
	if suffix != "" {
		gap = 1
	}
	textWidth := max(0, remaining-suffixWidth-gap)
	text = ansi.Truncate(text, textWidth, "…")

	line := prefix + text + strings.Repeat(" ", max(0, textWidth-lipgloss.Width(text)))
	if suffix != "" {
		line += " " + suffix
	}
	return line + strings.Repeat(" ", max(0, width-lipgloss.Width(line)))
}

// altRowBackground derives a subtle alternating-row background from bg by
// blending it toward white or black depending on bg's own perceived
// lightness — lightening dark themes, darkening light ones. tideui's
// Theme has no alt/stripe token, and several built-in themes are light
// (catppuccin-latte, gruvbox-light, tokyo-night-day, rose-pine-dawn), so a
// hardcoded hex would look wrong under at least one of them; this reacts
// to whatever the live theme picker (T) has set instead. Computed fresh
// per render rather than cached for the same reason.
func altRowBackground(bg lipgloss.Color) lipgloss.Color {
	base, err := colorful.Hex(string(bg))
	if err != nil {
		return bg
	}
	target := colorful.Color{R: 1, G: 1, B: 1}
	if _, _, l := base.Hsl(); l > 0.5 {
		target = colorful.Color{R: 0, G: 0, B: 0}
	}
	return lipgloss.Color(base.BlendLuv(target, 0.07).Hex())
}

func stripedRowBackground(renderer tideui.Renderer, alt, selected bool) lipgloss.Color {
	if selected {
		if color, ok := renderer.Styles.ItemSelected.GetBackground().(lipgloss.Color); ok {
			return color
		}
	}
	if alt {
		return altRowBackground(renderer.Styles.Theme.Bg)
	}
	return renderer.Styles.Theme.Bg
}

func foregroundSpan(text string, color, restore lipgloss.Color, bold bool) string {
	style := ansi.NewStyle().ForegroundColor(color)
	if bold {
		style = style.Bold()
	}
	restoreStyle := ansi.NewStyle().ForegroundColor(restore).Normal().Italic(false)
	return style.String() + text + restoreStyle.String()
}

// backgroundSpan is foregroundSpan for a span that needs to change
// background too (a selection/match highlight, not just colored text) —
// same non-resetting-restore shape: an absolute "\x1b[0m" reset would
// wipe out whatever background an outer, already-open Style.Render() call
// established before this span started, not just this span's own. bg/fg
// are the highlight's own colors; restoreBg/restoreFg are what the
// surrounding text's background/foreground should read as immediately
// after the span ends.
func backgroundSpan(text string, bg, fg, restoreBg, restoreFg lipgloss.Color, bold bool) string {
	style := ansi.NewStyle().BackgroundColor(bg).ForegroundColor(fg)
	if bold {
		style = style.Bold()
	}
	restoreStyle := ansi.NewStyle().BackgroundColor(restoreBg).ForegroundColor(restoreFg).Normal().Italic(false)
	return style.String() + text + restoreStyle.String()
}

// foregroundSpanDefault is foregroundSpan for text whose surrounding
// context has no specific foreground color to restore to (e.g. adjacent
// plain punctuation/whitespace that was never given an explicit
// foreground of its own) — it resets foreground/bold/italic back to the
// terminal's own default (SGR 39) instead of a specific color, using the
// same non-resetting-restore shape foregroundSpan/backgroundSpan use:
// never an absolute reset that would also wipe out whatever background an
// outer, already-open Style.Render() call established before this span
// started.
func foregroundSpanDefault(text string, color lipgloss.Color, bold, italic bool) string {
	style := ansi.NewStyle().ForegroundColor(color)
	if bold {
		style = style.Bold()
	}
	if italic {
		style = style.Italic(true)
	}
	restoreStyle := ansi.NewStyle().DefaultForegroundColor().Normal().Italic(false)
	return style.String() + text + restoreStyle.String()
}

func inspectorStatusText(ctr domain.Container) string {
	parts := []string{statusGlyph(ctr)}
	if ctr.State != "" {
		parts = append(parts, string(ctr.State))
	}
	if ctr.Health != "" {
		parts = append(parts, string(ctr.Health))
	}
	if ctr.Restarting {
		parts = append(parts, "restarting")
	}
	return strings.Join(parts, " ")
}

func inspectorStatusColor(ctr domain.Container) lipgloss.Color {
	if ctr.Restarting || ctr.State == domain.StateRestarting {
		return activePalette.Warn
	}
	switch ctr.Health {
	case domain.HealthHealthy:
		return activePalette.OK
	case domain.HealthUnhealthy:
		return activePalette.Bad
	case domain.HealthStarting, domain.HealthUnknown:
		return activePalette.Warn
	}
	switch ctr.State {
	case domain.StateRunning:
		return activePalette.OK
	case domain.StateStopped, domain.StateExited:
		return activePalette.Muted
	case domain.StateDead:
		return activePalette.Bad
	default:
		return activePalette.Info
	}
}

func severityColor(severity string) lipgloss.Color {
	switch severity {
	case "crit":
		return activePalette.Bad
	case "warn":
		return activePalette.Warn
	default:
		return activePalette.Muted
	}
}

func restartCountColor(count int) lipgloss.Color {
	if count <= 0 {
		return activePalette.Muted
	}
	if count < 3 {
		return activePalette.Warn
	}
	return activePalette.Bad
}

func detailHint(hasValue, openable bool) string {
	if !hasValue {
		return ""
	}
	if openable {
		return "c/o"
	}
	return "c"
}

type paneAction struct {
	key   string
	label string
	// raw skips the label's usual lowercasing — for live-typed content
	// (the log filter chip's input echo), which must show exactly what
	// the user typed, not a static hint.
	raw bool
}

func (m Model) withPaneActionStrip(renderer tideui.Renderer, pane pane, width int, content string) string {
	if m.focus != pane {
		return content
	}
	strip := m.renderPaneActionStrip(renderer, pane, width)
	if strip == "" {
		return content
	}
	contentRows := max(1, m.paneContentRows())
	footerRows := m.paneActionStripRows(pane)
	if footerRows == 0 || contentRows <= footerRows {
		return content
	}
	bodyRows := contentRows - footerRows
	lines := []string{}
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	if len(lines) > bodyRows {
		lines = lines[:bodyRows]
	}
	blank := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Width(width).Render("")
	for len(lines) < bodyRows {
		lines = append(lines, blank)
	}
	lines = append(lines, strip)
	return strings.Join(lines, "\n")
}

func (m Model) renderPaneActionStrip(renderer tideui.Renderer, pane pane, width int) string {
	actions := m.paneActions(pane)
	if len(actions) == 0 {
		return ""
	}
	chipBg := renderer.Styles.Theme.StatusBar
	if chipBg == "" {
		chipBg = renderer.Styles.Theme.Border
	}
	keyStyle := lipgloss.NewStyle().
		Background(renderer.Styles.Theme.BorderFocus).
		Foreground(styleForeground(renderer.Styles.PaneHeaderActive, renderer.Styles.Theme.Fg)).
		Bold(true)
	labelStyle := lipgloss.NewStyle().
		Background(chipBg).
		Foreground(styleForeground(renderer.Styles.StatusBar, renderer.Styles.Theme.StatusFg))
	gap := lipgloss.NewStyle().Background(renderer.Styles.Theme.Bg).Render(" ")
	parts := make([]string, 0, len(actions))
	for _, action := range actions {
		if action.key == "" || action.label == "" {
			continue
		}
		label := action.label
		if !action.raw {
			label = strings.ToLower(label)
		}
		chip := keyStyle.Render(" "+action.key+" ") + labelStyle.Render(label+" ")
		parts = append(parts, chip)
	}
	if len(parts) == 0 {
		return ""
	}
	line := ""
	for _, part := range parts {
		candidate := part
		if line != "" {
			candidate = line + gap + part
		}
		if lipgloss.Width(ansi.Strip(candidate)) > width {
			break
		}
		line = candidate
	}
	if line == "" {
		return ""
	}
	return renderer.Styles.DetailMeta.Width(width).Render(line)
}

// logFilterFieldAction is the Logs pane's live filter field, rendered as
// a pane-action chip right next to the live/pause one rather than a
// separate modal (see handleOverlayKey's overlayLogFilter case, which
// applies logDraft as the active filter on every keystroke, not just on
// enter). Idle, it's a "/" hint; once open (overlay == overlayLogFilter)
// it echoes exactly what's been typed so far with a trailing caret — raw:
// true so renderPaneActionStrip doesn't lowercase the user's own input;
// once closed with something typed, it keeps showing the active filter
// text instead of falling back to the generic hint, so it's still
// visible what's currently filtering.
func (m Model) logFilterFieldAction() paneAction {
	const maxFieldWidth = 40
	switch {
	case m.overlay == overlayLogFilter:
		return paneAction{key: "/", label: short(m.logDraft, maxFieldWidth) + "|", raw: true}
	case strings.TrimSpace(m.logFilter) != "":
		return paneAction{key: "/", label: short(m.logFilter, maxFieldWidth), raw: true}
	default:
		return paneAction{key: "/", label: "filter"}
	}
}

func (m Model) paneActions(pane pane) []paneAction {
	switch pane {
	case paneTree:
		var actions []paneAction
		if m.filter != "" {
			actions = append(actions, paneAction{key: "esc", label: "clear filter"})
		}
		actions = append(actions,
			paneAction{key: "/", label: "filter"},
			paneAction{key: "enter", label: "select"},
			paneAction{key: "space", label: "fold"},
			paneAction{key: "r", label: "refresh"},
			paneAction{key: "n", label: "new"},
		)
		if row := m.currentRow(); row != nil && row.container != nil {
			actions = append(actions, paneAction{key: "s", label: "start/stop"})
		}
		return actions
	case paneActivity:
		switch m.mode {
		case activityProblems:
			return []paneAction{
				{key: "enter", label: "inspect"},
				{key: "a", label: "analyze with AI"},
				{key: "r", label: "refresh"},
				{key: "l", label: "logs"},
				{key: "g", label: "stats"},
			}
		case activityStats:
			return []paneAction{
				{key: "r", label: "refresh"},
				{key: "l", label: "logs"},
				{key: "p", label: "problems"},
			}
		default:
			follow := paneAction{key: "space", label: "live"}
			if m.logFollow {
				follow = paneAction{key: "space", label: "pause"}
			}
			expand := paneAction{key: "L", label: "expand"}
			if m.logsExpanded {
				expand = paneAction{key: "L", label: "restore"}
			}
			return []paneAction{follow, m.logFilterFieldAction(), expand, {key: "c", label: "copy"}}
		}
	case paneInspector:
		return []paneAction{
			{key: "s", label: "start/stop"},
			{key: "alt+r", label: "restart"},
			{key: "l", label: "logs"},
			{key: "enter", label: "expand"},
			{key: "c", label: "copy"},
			{key: "o", label: "open"},
			{key: "e", label: "shell"},
			{key: "u", label: "replicate"},
			{key: "D", label: "delete"},
			{key: "C", label: "clone"},
			{key: "m", label: "edit"},
		}
	default:
		return nil
	}
}

func (m Model) renderOverlay(renderer tideui.Renderer) *tideui.Overlay {
	switch m.overlay {
	case overlayHelp:
		return m.helpOverlay(renderer)
	case overlayAppLog:
		width := min(96, max(40, m.width-8))
		budget := m.appLogBodyBudget()
		lines := m.appLogLines
		if len(lines) == 0 {
			lines = []string{"(nothing logged yet — turn on App log in Settings)"}
		}
		scroll := clamp(m.appLogScroll, 0, max(0, len(lines)-budget))
		end := min(len(lines), scroll+budget)
		copyLabel := "copy all"
		if m.appLogCopied {
			copyLabel = "copied!"
		}
		hints := []tideui.SoftHint{
			{Key: "c", Label: copyLabel},
			{Key: "esc/q", Label: "close"},
		}
		if len(lines) > budget {
			hints = append(hints, tideui.SoftHint{Key: "j/k", Label: fmt.Sprintf("scroll (%d/%d)", end, len(lines))})
		}
		content := renderer.RenderSoftBody(width, strings.Join(lines[scroll:end], "\n")+"\n\n"+
			renderer.RenderSoftHints(width-4, hints...))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "app log", Content: content, Width: width})
		return &overlay
	case overlayChangelog:
		return m.changelogOverlay(renderer)
	case overlayAbout:
		width := min(82, max(46, m.width-8))
		contentWidth := aboutContentWidth(m.width)
		// Pin the soft-panel surface to the fixed About background (see
		// aboutBackground): the soft chrome derives its base background from
		// Theme.Overlay, so overriding it here makes the border, padding and
		// hints dark gray too, not just the logo canvas.
		aboutRenderer := renderer
		aboutRenderer.Styles.Theme.Overlay = aboutBackground
		content := aboutRenderer.RenderSoftBody(width, m.aboutText(aboutRenderer, contentWidth)+"\n"+
			m.aboutExtras(aboutRenderer, contentWidth)+"\n\n"+
			aboutRenderer.RenderSoftHints(width-4, tideui.SoftHint{Key: "esc/A/q", Label: "close"}))
		overlay := aboutRenderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "about", Content: content, Width: width})
		return &overlay
	case overlayDashboard:
		return m.dashboardOverlay(renderer)
	case overlayFilter:
		width := min(72, max(40, m.width-8))
		input := renderer.Styles.InputFocused.Width(max(20, width-8)).Render(m.filterDraft)
		content := renderer.RenderSoftBody(width, input+"\n\n"+
			renderer.RenderSoftHints(width-4,
				tideui.SoftHint{Key: "enter", Label: "apply"},
				tideui.SoftHint{Key: "esc", Label: "cancel"},
			))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "filter", Content: content, Width: width})
		return &overlay
	case overlayLogFilter:
		// No modal: the Logs pane's own action strip shows the live input
		// in place (see logFilterFieldAction) — editing happens right next
		// to the log lines it's filtering, not in a separate overlay.
		return nil
	case overlayCommandPalette:
		return m.commandPaletteOverlay(renderer)
	case overlayThemePicker:
		overlay := m.themes.SoftModal(renderer, min(72, max(40, m.width-8)), max(8, m.height-4), "whatthedock")
		return &overlay
	case overlaySettings:
		return m.settingsOverlay(renderer)
	case overlaySystems:
		return m.systemsOverlay(renderer)
	case overlayCreate:
		return m.createOverlay(renderer)
	case overlayCopy:
		return m.copyOverlay(renderer)
	case overlayOpen:
		return m.openOverlay(renderer)
	case overlayDelete:
		return m.deleteOverlay(renderer)
	case overlayReplicate:
		return m.replicateOverlay(renderer)
	case overlayUpdate:
		return m.updateOverlay(renderer)
	case overlayEditScope:
		return m.editScopeOverlay(renderer)
	case overlayDeleteScope:
		return m.deleteScopeOverlay(renderer)
	case overlayDeleteStackConfirm:
		return m.deleteStackConfirmOverlay(renderer)
	case overlayImageCuration:
		return m.imageCurationOverlay(renderer)
	case overlayNetworkCuration:
		return m.networkCurationOverlay(renderer)
	case overlayVolumeCuration:
		return m.volumeCurationOverlay(renderer)
	case overlayComposeCuration:
		return m.composeCurationOverlay(renderer)
	case overlayInspectorDetail:
		return m.inspectorDetailOverlay(renderer)
	case overlayPaste:
		return m.pasteOverlay(renderer)
	case overlayHostPowerConfirm:
		return m.hostPowerConfirmOverlay(renderer)
	case overlayHostPowerPassword:
		return m.hostPowerPasswordOverlay(renderer)
	case overlayHostPowerProgress:
		return m.hostPowerProgressOverlay(renderer)
	case overlayRestoreComposeConfirm:
		return m.restoreComposeConfirmOverlay(renderer)
	case overlayRestartPolicy:
		return m.restartPolicyOverlay(renderer)
	case overlayResourceLimit:
		return m.resourceLimitOverlay(renderer)
	case overlayActivity:
		return m.activityOverlay(renderer)
	case overlayTemplates:
		return m.templatesOverlay(renderer)
	default:
		return nil
	}
}

// editScopeOverlay is the warn-and-offer prompt shown when "m" targets an
// individual container that's part of a multi-service project — see the
// "m" key handler and openEditWholeStackOverlay's doc comment.
func (m Model) editScopeOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	prompt := "No container selected."
	if selected := m.selectedContainer(); selected != nil {
		project := selected.Compose.Project
		count := siblingServiceCount(m.snapshot, project)
		prompt = fmt.Sprintf("Stack %q has %d services. Edit just %s, or the whole stack?", project, count, selected.Compose.Service)
	}
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter/e", Label: "this service"},
			tideui.SoftHint{Key: "s", Label: "whole stack"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "edit scope", Content: content, Width: width})
	return &overlay
}

// deleteScopeOverlay is editScopeOverlay's Delete counterpart, shown when
// "D" targets an individual container that's part of a multi-service
// project — see the "D" key handler. "s" here moves to
// deleteStackConfirmOverlay rather than deleting immediately: this is
// irreversible, so the escalation is itself just another prompt, not a
// shortcut past one.
func (m Model) deleteScopeOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	prompt := "No container selected."
	if selected := m.selectedContainer(); selected != nil {
		project := selected.Compose.Project
		count := siblingServiceCount(m.snapshot, project)
		prompt = fmt.Sprintf("Stack %q has %d services. Delete just %s, or the whole stack?", project, count, selected.Compose.Service)
	}
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter/d", Label: "this service"},
			tideui.SoftHint{Key: "s", Label: "whole stack"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "delete scope", Content: content, Width: width})
	return &overlay
}

// deleteStackConfirmOverlay is the itemized whole-project delete confirm
// — reached either directly from the project/folder row or via
// deleteScopeOverlay's "s". Names exactly what's being destroyed (service
// count/list, and the compose file path that's about to be removed)
// rather than a bare "are you sure", matching the same plain y/n every
// other Delete/Replicate/Create confirm in this app already uses — the
// itemization is the safety margin here, not extra confirmation friction
// beyond that established precedent. Built entirely from m.snapshot (no
// disk/SSH read at render time): service names/count come from
// domain.Project.Services, already grouped from live Docker state, the
// same source stack create's own confirm step uses.
func (m Model) deleteStackConfirmOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	project := m.deleteStackTargetProject()
	files := m.deleteFiles
	if m.deleteProject == "" {
		files = m.resolveProjectComposeFiles(project)
	}
	composeFile := "its Compose file"
	if len(files) > 1 {
		composeFile = fmt.Sprintf("all %d recorded Compose files", len(files))
	} else if len(files) == 1 {
		composeFile = files[0]
	}
	var names []string
	for _, p := range m.snapshot.Projects {
		if p.Name != project {
			continue
		}
		for _, svc := range p.Services {
			names = append(names, svc.Name)
		}
	}
	prompt := fmt.Sprintf("Delete stack %q? This stops and removes %d services (%s) and deletes %s. This cannot be undone.",
		project, len(names), summarizeServiceNames(names, 6), short(composeFile, max(12, contentWidth-40)))
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "y", Label: "delete stack"},
			tideui.SoftHint{Key: "n/esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "delete stack", Content: content, Width: width})
	return &overlay
}

// hostPowerConfirmOverlay is the itemized shutdown/reboot confirm reached
// via Ctrl-K — names exactly what's about to happen (which running
// containers get stopped first, and what the host itself then does) and
// requires typing the host's own name to arm it, so the action can't fire
// from a single mis-key or a mis-highlighted command-palette row.
func (m Model) hostPowerConfirmOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	kind := m.hostPowerKind
	host := m.provider.Host()
	running := runningContainers(m.snapshot)
	names := make([]string, 0, len(running))
	for _, c := range running {
		names = append(names, c.DisplayName())
	}
	var prompt string
	if len(names) > 0 {
		prompt = fmt.Sprintf("%s %q? This stops %d running container(s) (%s) first, then the host %s. This cannot be undone.",
			kind.promptVerb(), host.Name, len(names), summarizeServiceNames(names, 6), kind.outcome())
	} else {
		prompt = fmt.Sprintf("%s %q? The host %s. This cannot be undone.", kind.promptVerb(), host.Name, kind.outcome())
	}
	lines := []string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.Styles.DetailMeta.Width(contentWidth).Render(
			fmt.Sprintf("Type the host name %q to confirm:", host.Name)),
		renderer.Styles.InputFocused.Width(contentWidth).Render(string(m.hostPowerConfirmInput)),
	}
	if typed := strings.TrimSpace(string(m.hostPowerConfirmInput)); typed != "" && !m.hostPowerConfirmMatches() {
		lines = append(lines, renderer.Styles.DetailMeta.Width(contentWidth).Render(
			"name does not match — esc to cancel"))
	}
	lines = append(lines, "",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter", Label: kind.label()},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		),
	)
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: kind.label(), Content: content, Width: width})
	return &overlay
}

// hostPowerPasswordOverlay is the in-app sudo password prompt shown when
// the non-interactive shutdown/reboot attempt needed one — plain text, no
// ripple.Model involved (see handleHostPowerPasswordKey's doc comment for
// why a password field never reuses that editor). Every typed character
// renders as "•"; the raw buffer never appears here or anywhere else.
func (m Model) hostPowerPasswordOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	kind := m.hostPowerKind
	host := m.provider.Host()
	lines := []string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(
			fmt.Sprintf("Authenticating to %s %q — containers are already stopped.", kind.verb(), host.Name)),
	}
	if m.hostPowerPasswordError != "" {
		lines = append(lines, renderer.Styles.DetailMeta.Width(contentWidth).Render("sudo: "+m.hostPowerPasswordError))
	}
	lines = append(lines,
		"",
		renderer.Styles.DetailMeta.Width(contentWidth).Render("password: "+strings.Repeat("•", len(m.hostPowerPassword))),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter", Label: "submit"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		),
	)
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "sudo password", Content: content, Width: width})
	return &overlay
}

// hostPowerProgressOverlay stays open for the whole stop-containers-then-
// run-shutdown sequence (and again during a password-authenticated retry)
// — reuses createActionProgressView (internal/ui/create_view.go), the same
// percentage-bar-plus-live-text building block the create-form's confirm
// step already uses, driven here by tickHostPowerActionProgress instead of
// tickCreateActionProgress. No y/n hints — nothing to confirm mid-flight,
// matching how Replicate/Delete Stack's own busy state offers no cancel.
func (m Model) hostPowerProgressOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	kind := m.hostPowerKind
	host := m.provider.Host()
	header := renderer.Styles.DetailMeta.Width(contentWidth).Render(
		fmt.Sprintf("%s %q…", kind.progressVerb(), host.Name))
	progressText := strings.TrimSpace(m.actionProgressText)
	if progressText == "" {
		progressText = "working…"
	}
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		header,
		"",
		createActionProgressView(renderer, contentWidth, m.actionProgressPercent, progressText),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: kind.label(), Content: content, Width: width})
	return &overlay
}

// restoreComposeConfirmOverlay confirms restoring a Compose service's base
// file from its most recent WhatTheDock pre-apply backup. It names the file
// and makes clear the current contents are snapshotted first (so the restore
// is reversible) and that Replicate still has to run to apply it.
func (m Model) restoreComposeConfirmOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	target := short(m.restoreComposeBase, max(12, contentWidth-4))
	prompt := "Restore " + target + " from its most recent WhatTheDock backup? " +
		"The current file is snapshotted first, so this is reversible — but any changes since that backup are replaced."
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "y", Label: "restore"},
			tideui.SoftHint{Key: "n/esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "restore backup", Content: content, Width: width})
	return &overlay
}

// deleteOverlay confirms Delete. The prompt reads the same for Compose
// services and standalone containers — both are a real, permanent removal
// (see Model.startDelete) — even though the Compose path additionally has
// to delete the service's definition (override and/or base file block),
// not just its container.
func (m Model) deleteOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	prompt := "No container selected."
	if selected := m.deleteSelectedContainer(); selected != nil {
		if selected.Compose.Project != "" {
			prompt = "Delete service " + selected.Compose.Service + "? This stops and removes its containers and removes its definition from the Compose files."
		} else {
			prompt = "Remove container " + selected.DisplayName() + "?"
		}
	}
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "y", Label: "delete"},
			tideui.SoftHint{Key: "n/esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "delete", Content: content, Width: width})
	return &overlay
}

// replicateOverlay confirms Replicate — pulling a fresh image and
// recreating the container/service in place under the same identity.
func (m Model) replicateOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	prompt := "No container selected."
	if selected := m.selectedContainer(); selected != nil {
		target := selected.DisplayName()
		if selected.Compose.Project != "" {
			target = selected.Compose.Service
		}
		prompt = "Pull the latest image and recreate " + target + " in place?"
	}
	content := renderer.RenderSoftBody(width, strings.Join([]string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "y", Label: "replicate"},
			tideui.SoftHint{Key: "n/esc", Label: "cancel"},
		),
	}, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "replicate", Content: content, Width: width})
	return &overlay
}

// updateOverlay confirms installing an available update — see
// Model.handleUpdateKey: y downloads and installs it in place, n/esc
// dismisses and remembers this version as ignored (see
// updateIgnoredVersion) so the automatic check won't prompt again for it.
// Once installing, the same overlay switches to a progress bar (see
// updateProgressBar) instead of the y/n hints — visible confirmation that
// something is actually happening, not just a status-bar line the user
// might not be looking at. Once installed, it switches again to a success
// message with an "enter restart" hint (see updateInstallSucceeded).
func (m Model) updateOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(72, max(40, m.width-8))
	contentWidth := width - 4
	title := "update available"
	var lines []string
	switch {
	case m.updateInstallSucceeded:
		title = "update installed"
		lines = []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Updated whatthedock to " + m.updateAvailableVersion + "."),
			"",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "enter", Label: "restart"},
			),
		}
	case m.updateInstalling:
		title = "installing update"
		label := fmt.Sprintf("Installing whatthedock %s… %d%%", m.updateAvailableVersion, m.updateInstallProgress)
		lines = []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render(label),
			"",
			updateProgressBar(renderer, m.updateInstallProgress, contentWidth),
		}
	default:
		prompt := fmt.Sprintf("whatthedock %s is available (you have %s). Download and install it now?", m.updateAvailableVersion, m.appVersion)
		lines = []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
			"",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "y", Label: "update"},
				tideui.SoftHint{Key: "n/esc", Label: "ignore"},
			),
		}
	}
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: title, Content: content, Width: width})
	return &overlay
}

// updateProgressBar renders a plain linear 0-100% fill for the update
// overlay's install progress. Deliberately linear rather than the
// sqrt-scaled perceptual fill dashboardMemMeter uses — this is a literal
// percentage of a fixed-duration fake animation, not an area meter. Every
// cell sets its own background explicitly (matching dashboardMemMeter's own
// pattern), so concatenating the filled/empty spans on one line is safe —
// neither depends on an ambient background surviving the other's reset.
func updateProgressBar(renderer tideui.Renderer, pct int, width int) string {
	width = max(1, width)
	pct = clamp(pct, 0, 100)
	bg, ok := renderer.Styles.DetailMeta.GetBackground().(lipgloss.Color)
	if !ok {
		bg = renderer.Styles.Theme.Bg
	}
	filled := clamp(width*pct/100, 0, width)
	full := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.BorderFocus).Render(strings.Repeat("█", filled))
	empty := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed).Render(strings.Repeat("░", width-filled))
	return full + empty
}

func (m Model) openOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(82, max(46, m.width-8))
	contentWidth := width - 4
	rows := m.openRows()
	lines := make([]string, 0, len(rows)+4)
	if len(rows) == 0 {
		lines = append(lines, renderer.Styles.DetailMeta.Render("No openable details."))
	} else {
		for i, row := range rows {
			lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     row.label + "  " + row.value,
				Suffix:   short(row.target, max(12, contentWidth-30)),
				Selected: i == m.openCursor,
			}, contentWidth))
		}
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "enter", Label: "open"},
		tideui.SoftHint{Key: "esc/o", Label: "close"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "open", Content: content, Width: width})
	return &overlay
}

// windowAroundCursor returns the [start, end) slice bounds into a total-item
// list that keep cursor visible within a budget-sized window — the same
// "viewport follows the selection" behavior a normal scrolling listbox has,
// without needing separately persisted scroll state the way helpScroll does
// (there's no cursor to follow in the plain-text help overlay).
func windowAroundCursor(total, cursor, budget int) (start, end int) {
	if total <= budget {
		return 0, total
	}
	start = clamp(cursor-budget+1, 0, total-budget)
	if cursor < start {
		start = cursor
	}
	return start, start + budget
}

// restartPolicyOverlay renders the overlayRestartPolicy picker — a short,
// fixed list of Docker restart-policy values with the selected container's
// current policy preselected. Mirrors copyOverlay's list/selection shape
// (no scrolling needed: the four options always fit).
func (m Model) restartPolicyOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(60, max(40, m.width-8))
	contentWidth := width - 4
	lines := make([]string, 0, len(restartPolicyOptions)+3)
	selected := m.selectedContainer()
	if selected != nil {
		lines = append(lines, renderer.Styles.DetailMeta.Width(contentWidth).Render("Restart policy for "+selected.DisplayName()+":"))
	}
	lines = append(lines, "")
	for i, option := range restartPolicyOptions {
		lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
			Text:     option,
			Selected: i == m.restartPolicyCursor,
		}, contentWidth))
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "enter", Label: "apply"},
		tideui.SoftHint{Key: "↑/↓", Label: "choose"},
		tideui.SoftHint{Key: "esc", Label: "cancel"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "restart policy", Content: content, Width: width})
	return &overlay
}

// resourceLimitOverlay renders overlayResourceLimit — a single-line editor
// for a CPU or memory limit, showing the current value and the accepted
// syntax. Mirrors overlayFilter's input rendering.
func (m Model) resourceLimitOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(64, max(44, m.width-8))
	contentWidth := width - 4
	prompt := "Memory limit (e.g. 512m, 1g, or bytes; 0 = no limit):"
	if m.resourceLimitKind == "cpu" {
		prompt = "CPU limit in cores (e.g. 0.5, 1, 2; 0 = no limit):"
	}
	lines := []string{
		renderer.Styles.DetailMeta.Width(contentWidth).Render(prompt),
		"",
		renderer.Styles.InputFocused.Width(max(20, contentWidth-4)).Render(m.resourceLimitDraft),
	}
	if m.resourceLimitErr != "" {
		lines = append(lines, "", renderer.Styles.DetailMeta.Foreground(lipgloss.Color(activePalette.Bad)).Width(contentWidth).Render("error: "+m.resourceLimitErr))
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "enter", Label: "apply"},
		tideui.SoftHint{Key: "esc", Label: "cancel"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: m.resourceLimitKind + " limit", Content: content, Width: width})
	return &overlay
}

func (m Model) copyOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(82, max(46, m.width-8))
	contentWidth := width - 4
	rows := m.copyRows()
	lines := make([]string, 0, len(rows)+4)
	if len(rows) == 0 {
		lines = append(lines, renderer.Styles.DetailMeta.Render("No copyable details."))
	} else {
		budget := m.softOverlayBodyBudget()
		rowBudget := budget
		if len(rows) > budget {
			// Reserve room for the "N more" indicator lines below so they
			// can't themselves push the list past the overlay's budget.
			rowBudget = max(1, budget-2)
		}
		start, end := windowAroundCursor(len(rows), m.copyCursor, rowBudget)
		if start > 0 {
			lines = append(lines, renderer.Styles.DetailMeta.Render(fmt.Sprintf("▲ %d more", start)))
		}
		for i := start; i < end; i++ {
			row := rows[i]
			lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     row.label,
				Suffix:   short(row.value, max(12, contentWidth-24)),
				Selected: i == m.copyCursor,
			}, contentWidth))
		}
		if end < len(rows) {
			lines = append(lines, renderer.Styles.DetailMeta.Render(fmt.Sprintf("▼ %d more", len(rows)-end)))
		}
	}
	lines = append(lines, "", renderer.RenderSoftHints(contentWidth,
		tideui.SoftHint{Key: "enter", Label: "copy"},
		tideui.SoftHint{Key: "esc/c", Label: "close"},
	))
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "copy", Content: content, Width: width})
	return &overlay
}

// settingsBodyBudget is softOverlayBodyBudget's usual list-content
// allowance, minus 2 more when the Config path footer line is also going
// to be appended below the scrollable row list (see settingsOverlay) — the
// generic 6-line chrome reservation in softOverlayBodyBudget only accounts
// for one blank+hints footer, not an extra Config block on top of it.
func (m Model) settingsBodyBudget() int {
	budget := m.softOverlayBodyBudget()
	if m.settingsPath != "" {
		budget -= 2
	}
	return max(3, budget)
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

	settingsRows := m.settingsRows()
	sections := settingsSections(settingsRows)
	active := settingsSectionIndex(sections, m.settingsCursor)

	side := make([]string, 0, len(sections)*2)
	for i, section := range sections {
		text := "  " + section.title
		if i == active && m.settingsPaneFocus {
			text = "› " + section.title
		}
		side = append(side, renderer.RenderSoftRow(tideui.SoftRow{Text: text, Selected: i == active && !m.settingsPaneFocus}, sideWidth))
	}

	var lines []string
	cursorLine := 0
	if len(sections) > 0 {
		section := sections[active]
		title := tideui.SoftRow{Text: section.title, Muted: true}
		if compact {
			title = tideui.SoftRow{Text: fmt.Sprintf("‹ %s ›  %d/%d", section.title, active+1, len(sections)), Selected: !m.settingsPaneFocus}
		}
		lines = append(lines, renderer.RenderSoftRow(title, paneWidth), "")
		for i := section.start; i < section.end; i++ {
			row := settingsRows[i]
			suffix := row.value
			// Reset defaults has nothing dynamic to say, so it keeps the plain
			// "enter" affordance — but Check for update's whole point is to
			// show what the last check found (checking…/vX.Y.Z available/up to
			// date/check failed), which "enter" was silently overwriting.
			if row.kind == settingsRowAction && row.action != settingsActionCheckUpdate {
				suffix = "enter"
			}
			if m.settingsEditingField == row.label {
				suffix = m.settingsEditValueWithCaret(row)
			}
			lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{Text: row.label, Suffix: suffix, Selected: m.settingsPaneFocus && i == m.settingsCursor}, paneWidth))
			if i == m.settingsCursor {
				cursorLine = len(lines) - 1
			}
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
		pane = append(pane, renderer.RenderSoftRow(tideui.SoftRow{Text: fmt.Sprintf("▲ %d more", start), Muted: true}, paneWidth))
	}
	pane = append(pane, lines[start:end]...)
	if end < len(lines) {
		pane = append(pane, renderer.RenderSoftRow(tideui.SoftRow{Text: fmt.Sprintf("▼ %d more", len(lines)-end), Muted: true}, paneWidth))
	}

	// Every cell, padding and divider included, goes through RenderSoftRow
	// so it carries the panel's own surface colour rather than the theme Bg.
	if compact {
		side = nil
	}
	height := max(len(side), len(pane))
	blankSide := renderer.RenderSoftRow(tideui.SoftRow{}, sideWidth)
	blankPane := renderer.RenderSoftRow(tideui.SoftRow{}, paneWidth)
	divider := renderer.RenderSoftRow(tideui.SoftRow{Text: " │", Muted: true}, 3)
	rows := make([]string, height)
	if compact {
		divider, blankSide = "", ""
	}
	for i := range rows {
		left, right := blankSide, blankPane
		if i < len(side) {
			left = side[i]
		}
		if i < len(pane) {
			right = pane[i]
		}
		rows[i] = left + divider + right
	}
	body := strings.Join(rows, "\n")

	visible := []string{body}
	if m.settingsPath != "" {
		visible = append(visible, "", renderer.Styles.DetailMeta.Width(contentWidth).Render("Config  "+m.settingsPath))
	}
	switch {
	case m.settingsEditingField != "":
		visible = append(visible, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		))
	case m.settingsPaneFocus:
		visible = append(visible, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter/space", Label: "change"},
			tideui.SoftHint{Key: "h/l", Label: "previous/next"},
			tideui.SoftHint{Key: "ctrl+s", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "back"},
		))
	default:
		visible = append(visible, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "j/k", Label: "section"},
			tideui.SoftHint{Key: "enter/l", Label: "edit"},
			tideui.SoftHint{Key: "ctrl+s", Label: "save"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
		))
	}
	content := renderer.RenderSoftBody(width, strings.Join(visible, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "settings", Content: content, Width: width})
	return &overlay
}

func (m Model) systemsOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(86, max(50, m.width-8))
	contentWidth := width - 4
	var rows []string
	switch m.systemMode {
	case systemModeEdit:
		title := "add system"
		if !m.systemDraftNew {
			title = "edit system"
		}
		for _, field := range m.visibleSystemFields() {
			label, value := m.systemFieldDisplay(field)
			if field == m.systemField && !m.isSystemChoiceField() {
				value = m.systemFieldValueWithCaret()
			}
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     label,
				Suffix:   short(value, max(12, contentWidth-22)),
				Selected: field == m.systemField,
			}, contentWidth))
		}
		rows = append(rows, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "ctrl+s", Label: "save"},
			tideui.SoftHint{Key: "enter", Label: "next/change"},
			tideui.SoftHint{Key: "esc", Label: "cancel"},
			tideui.SoftHint{Key: "h/l", Label: "change choice"},
			tideui.SoftHint{Key: "ctrl+u", Label: "clear"},
		))
		content := renderer.RenderSoftBody(width, strings.Join(rows, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: title, Content: content, Width: width})
		return &overlay
	case systemModeDelete:
		system := m.currentSystem()
		rows = append(rows,
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Delete "+system.Name+"?"),
			"",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "y", Label: "delete"},
				tideui.SoftHint{Key: "n/esc", Label: "cancel"},
			),
		)
		content := renderer.RenderSoftBody(width, strings.Join(rows, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "delete system", Content: content, Width: width})
		return &overlay
	default:
		systems := config.NormalizeSystems(config.Settings{ActiveSystem: m.activeSystem, Systems: m.systems}).Systems
		for i, system := range systems {
			prefix := "  "
			if system.ID == m.activeSystem {
				prefix = "* "
			}
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     prefix + system.Name,
				Suffix:   systemSummary(system),
				Selected: i == m.systemsCursor,
			}, contentWidth))
		}
		rows = append(rows, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "enter", Label: "switch"},
			tideui.SoftHint{Key: "t", Label: "test"},
			tideui.SoftHint{Key: "a", Label: "add"},
			tideui.SoftHint{Key: "e", Label: "edit"},
			tideui.SoftHint{Key: "d", Label: "delete"},
			tideui.SoftHint{Key: "esc", Label: "close"},
		))
		content := renderer.RenderSoftBody(width, strings.Join(rows, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "systems", Content: content, Width: width})
		return &overlay
	}
}

func (m Model) systemFieldDisplay(field systemField) (string, string) {
	switch field {
	case systemFieldName:
		return "Name", m.systemDraft.Name
	case systemFieldKind:
		return "Kind", m.systemDraft.Kind
	case systemFieldDockerHost:
		return "Docker host", emptyAsDefault(m.systemDraft.DockerHost)
	case systemFieldSSHHost:
		return "Host", m.systemDraft.SSHHost
	case systemFieldSSHUser:
		return "User", emptyAsDefault(m.systemDraft.SSHUser)
	case systemFieldSSHPort:
		return "Port", emptyAsDefault(m.systemDraft.SSHPort)
	case systemFieldSSHAuth:
		return "Auth", systemAuthLabel(m.systemDraft.SSHAuth)
	case systemFieldSSHPassword:
		return "Password", m.systemPasswordFieldDisplay()
	case systemFieldRemoteSocket:
		return "Remote socket", m.systemDraft.RemoteSocket
	case systemFieldLocalSocket:
		return "Local socket", m.systemDraft.LocalSocket
	default:
		return "", ""
	}
}

func systemSummary(system config.System) string {
	switch system.Kind {
	case "ssh":
		if system.SSHHost != "" {
			return "ssh " + systems.SSHTarget(system)
		}
		return "ssh"
	case "local", "":
		return emptyAsDefault(system.DockerHost)
	default:
		return system.Kind
	}
}

func emptyAsDefault(value string) string {
	if strings.TrimSpace(value) == "" {
		return "default"
	}
	return value
}

func (m Model) commandListRows() int {
	return max(1, m.height-8)
}

func (m Model) commandPaletteOverlay(renderer tideui.Renderer) *tideui.Overlay {
	items := m.filteredCommands()
	width := min(76, max(16, m.width-2))
	contentWidth := width - 4
	query := m.commandFilter + "│"
	inputWidth := max(1, contentWidth-2)
	if overflow := lipgloss.Width(query) - inputWidth; overflow > 0 {
		query = ansi.Cut(query, overflow, lipgloss.Width(query))
	}
	input := padPlainLine(renderer.Styles.OverlayBody.Copy().Bold(true), "> "+query, contentWidth)

	var rows []string
	selectedRow := 0
	lastCategory := ""
	cursor := clamp(m.commandCursor, 0, max(0, len(items)-1))
	for i, item := range items {
		if item.Category != lastCategory {
			rows = append(rows, padPlainLine(renderer.Styles.DetailMeta, strings.ToUpper(item.Category), contentWidth))
			lastCategory = item.Category
		}
		if i == cursor {
			selectedRow = len(rows)
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
			Text:     item.Name,
			Suffix:   item.Shortcut,
			Selected: i == cursor,
			Muted:    !item.Enabled,
		}, contentWidth))
	}
	hint := "↑↓ move  esc close  enter run"
	if len(items) == 0 {
		rows = append(rows, renderer.Styles.DetailMeta.Render("No matching commands."))
		hint = "esc close  ctrl+u clear"
	} else if !items[cursor].Enabled {
		hint = "Unavailable  esc close  ↑↓ move"
	}
	start, end := visibleRange(len(rows), selectedRow, m.commandListRows())
	if len(rows) > end-start {
		hint = fmt.Sprintf("%d/%d  %s", cursor+1, len(items), hint)
	}
	body := []string{input}
	body = append(body, rows[start:end]...)
	body = append(body, padPlainLine(renderer.Styles.DetailMeta, hint, contentWidth))
	content := renderer.RenderSoftBody(width, strings.Join(body, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "command", Content: content, Width: width})
	return &overlay
}

func (m Model) statusLeft(renderer tideui.Renderer) string {
	host := m.provider.Host().Name
	prefix := " " + host + " "
	if m.statusErr {
		return renderer.Styles.StatusError.Render(prefix + m.status)
	}
	if m.busy && !(m.overlay == overlayCreate && m.createDraft.Confirming) {
		// An in-flight action without a local progress surface is the most
		// relevant thing to show right after an outright error, since the
		// user just triggered it and previously saw nothing at all here for
		// up to two minutes.
		glyph := spinnerGlyph(m.statusPulseFrame)
		color := pulseDotColor(m.statusPulseFrame, renderer.Styles.Theme.Unread)
		spinner := lipgloss.NewStyle().Background(renderer.Styles.Theme.StatusBar).Foreground(lipgloss.Color(color)).Bold(true).Render(" " + glyph + " ")
		return renderer.Styles.StatusSuccess.Render(prefix) + spinner + renderer.Styles.StatusBar.Render(m.status)
	}
	if m.eventsReconnecting {
		// A dropped event stream is a real problem, but a quieter one than
		// something the user is actively waiting on.
		return renderer.Styles.StatusNotice.Render(prefix + spinnerGlyph(m.statusPulseFrame) + " reconnecting to Docker…")
	}
	if m.mode == activityLogs && (strings.TrimSpace(m.logFilter) != "" || m.logLevel != logSeverityAll) {
		return renderer.Styles.StatusNotice.Render(prefix+"logs: "+filterStatus(m.logFilter, m.logLevel)) + renderer.Styles.StatusBar.Render(" "+m.status)
	}
	if strings.TrimSpace(m.filter) != "" {
		return renderer.Styles.StatusNotice.Render(prefix+"filter: "+m.filter) + renderer.Styles.StatusBar.Render(" "+m.status)
	}
	if strings.TrimSpace(m.status) == "" {
		return renderer.Styles.StatusBar.Render(prefix + m.status)
	}
	if m.status == "Docker connected" {
		// A steady connection doesn't need to keep saying so in words — a
		// breathing dot in place of the text is the same "all good" signal
		// without permanently occupying the status line with static text.
		dotColor := pulseDotColor(m.statusPulseFrame, renderer.Styles.Theme.Unread)
		dot := lipgloss.NewStyle().Background(renderer.Styles.Theme.StatusBar).Foreground(lipgloss.Color(dotColor)).Bold(true).Render(" ● ")
		return renderer.Styles.StatusSuccess.Render(prefix) + dot
	}
	return renderer.Styles.StatusSuccess.Render(prefix + m.status)
}

// pulseDotColor computes the connected-status dot's current color: a smooth
// breathing fade between a dim base and the theme's own accent green, so
// the pulse rides the same green every other "success" indicator uses
// rather than a hardcoded color.
func pulseDotColor(frame int, bright lipgloss.Color) string {
	const period = 24.0 // ticks per full breathing cycle (150ms * 24 ≈ 3.6s)
	t := (math.Sin(2*math.Pi*float64(frame)/period) + 1) / 2
	return lerpHexColor("#16281c", string(bright), t)
}

// busySpinnerFrames sources its glyphs from the shared Tide-family
// cli-spinners library rather than hand-rolling a frame set. Only the frame
// data is used — the library's own Spinner/Start/Success machinery manages
// the terminal cursor directly, which assumes it owns the terminal; inside
// a Bubble Tea program the screen is already owned by the render loop, so
// the frames are animated through that loop instead (see spinnerGlyph,
// driven by the same m.statusPulseFrame tick as the connected-status dot).
var busySpinnerFrames = sp.All["braille"].Frames

func spinnerGlyph(frame int) string {
	if len(busySpinnerFrames) == 0 {
		return "•"
	}
	return busySpinnerFrames[frame%len(busySpinnerFrames)]
}

// statusLegendEntries mirrors inspectorStatusColor/statusGlyph exactly —
// same glyphs, same colors, same order a container could actually be
// found in — so the legend never drifts out of sync with what the tree
// and inspector panes actually show. It is a function, not a package
// variable: the colors come from activePalette, which View refreshes every
// frame, and a value built once at init would keep the default theme's
// colors after a theme change.
func statusLegendEntries() []struct {
	glyph string
	color lipgloss.Color
	label string
} {
	return []struct {
		glyph string
		color lipgloss.Color
		label string
	}{
		{"●", activePalette.OK, "healthy / running"},
		{"▲", activePalette.Warn, "restarting"},
		{"○", activePalette.Muted, "stopped, exited cleanly"},
		{"✖", activePalette.Bad, "dead"},
		{"!", activePalette.Bad, "unhealthy"},
	}
}

// statusLegendLineCount includes the heading and one line per status.
var statusLegendLineCount = 1 + len(statusLegendEntries())

// statusLegendLines renders the same container-status glyphs and colors
// used in the tree/inspector panes for the Status Colors help category.
// Every segment gets the panel's own background and foreground explicitly,
// the same way create_view.go's preview column does — RenderSoftBody skips
// applying its own default styling to any line that already contains an
// escape code (see its own source), so a line built from healthSpan
// (foreground-only, by design — see healthSpan's doc comment) needs its
// background supplied some other way, or the glyph and label would fall
// through to the terminal's raw background instead of the panel's.
func statusLegendLines(renderer tideui.Renderer) []string {
	panelBG := renderer.Styles.OverlayBody.GetBackground()
	textFg := styleForeground(renderer.Styles.OverlayBody, renderer.Styles.Theme.Fg)
	panel := lipgloss.NewStyle().Background(panelBG).Foreground(textFg)
	lines := make([]string, 0, statusLegendLineCount)
	lines = append(lines, panel.Render("Status colors:"))
	for _, entry := range statusLegendEntries() {
		raw := healthSpan(entry.glyph, entry.color, textFg) + "  " + entry.label
		lines = append(lines, panel.Render(raw))
	}
	return lines
}

// softOverlayBodyBudget is how many body rows fit in a SoftPanelOverlay
// before tideui's overlay compositor silently truncates the bottom (see
// the comment on helpLines) — 4 lines of chrome outside the body content
// (the title-bearing top border, RenderSoftBody's blank top/bottom pad,
// and the bottom border) plus 2 more for the blank separator and hints
// line every soft overlay in this file appends after its list/text body.
func (m Model) softOverlayBodyBudget() int {
	return max(3, (m.height-1)-6)
}

// appLogBodyBudget is how many appLogLines rows fit in the app-log overlay
// at once — no status legend to subtract for, unlike helpBodyBudget, so
// it's just the plain softOverlayBodyBudget allowance.
func (m Model) appLogBodyBudget() int {
	return m.softOverlayBodyBudget()
}

// dashboardListBudget is how many list lines fit under the header block
// (see dashboardHeaderLineCount), within softOverlayBodyBudget's allowance
// — same shape as helpBodyBudget subtracting the status legend.
func (m Model) dashboardListBudget() int {
	return max(3, m.softOverlayBodyBudget()-m.dashboardHeaderLineCount())
}

// dashboardWarnPct/dashboardCritPct are the absolute utilization
// thresholds the whole Dashboard uses to decide when a CPU/memory number
// stops being "just information" and starts being worth a warning color.
// This is the fix for the redesign's core complaint: the pre-redesign
// version colored every graph via statHeatColor's *relative* gradient —
// each sample's level relative to that one container's own historical
// max — so a container quietly parked at 0.4% memory but sitting at its
// own all-time peak lit up the same hot orange/red as a container
// actually exhausting its limit. Comparing against fixed, absolute
// percentages instead means low utilization reliably looks low no matter
// how flat that container's own history happens to be.
const (
	dashboardCautionPct = 50.0
	dashboardWarnPct    = 70.0
	dashboardCritPct    = 90.0
)

// dashboardThresholdColor is neutral below dashboardWarnPct, amber from
// there to dashboardCritPct, and red at/above it — reusing the exact red
// statusLegendEntries already assigns to "dead/unhealthy" so a critical
// CPU/memory number reads as the same kind of trouble as a stopped
// container, not a different color language. This is the two-band version
// used for plain text (dashboardSummaryLine's RAM figure): text that stays
// unstyled until it actually needs a warning reads calmer than text that's
// always tinted something. dashboardGraphColor below is the four-band
// green→yellow→orange→red version for the Dashboard's actual graphs (the
// CPU gauge, the memory meter), where a resting baseline color is the
// point.
func dashboardThresholdColor(pct float64, neutral lipgloss.Color) lipgloss.Color {
	switch {
	case pct >= dashboardCritPct:
		return activePalette.Bad
	case pct >= dashboardWarnPct:
		return activePalette.Warn
	default:
		return neutral
	}
}

// dashboardGraphColor grades a percentage into the Dashboard's CPU
// gradient — heatColorFrom blended from a green "cold" baseline,
// continuously through yellow/orange/red at exactly the
// dashboardCautionPct/dashboardWarnPct/dashboardCritPct fractions of
// 100, rather than the flat 4-band steps this used to snap between. The
// CPU gauge uses this instead of dashboardThresholdColor's plain-text
// neutral/amber/red so a healthy container has a resting baseline color
// to climb away from — the same green→red gradient family the
// single-container Stats pane's statHeatColor uses, but graded on the
// fleet-wide absolute cutoffs above rather than that pane's
// per-container relative scale (see dashboardWarnPct's own doc comment
// for why the Dashboard deliberately stays absolute).
// dashboardMemColor below is Memory's own version of this, with its own
// distinct (slightly different) green identity color so the two rows
// don't share one identical baseline hue.
func dashboardGraphColor(pct float64) lipgloss.Color {
	return heatColorFrom(activePalette.OK, pct/100)
}

// dashboardMemColor is dashboardGraphColor's Memory counterpart — same
// continuous grading, starting from Memory's own green identity color
// instead of CPU's cyan, so the two rows read as distinct metrics
// rather than sharing one baseline hue.
func dashboardMemColor(pct float64) lipgloss.Color {
	return heatColorFrom(activePalette.OKAlt, pct/100)
}

// dashboardStatusWords labels dashboardSummaryLine's per-status counts —
// mirrors statusLegendEntries' glyph set exactly (see its own doc
// comment) so the header never drifts out of sync with what the tree/
// inspector panes and the Problems pane already call each state.
var dashboardStatusWords = map[string]string{
	"●": "RUNNING",
	"▲": "RESTARTING",
	"○": "STOPPED",
	"✖": "DEAD",
	"!": "UNHEALTHY",
}

// dashboardSortMode is the Dashboard list's ordering. Name is alphabetical;
// the metric modes put the heaviest container first, so the "N more"
// overflow hides the quiet ones rather than the culprits.
type dashboardSortMode int

const (
	dashboardSortName dashboardSortMode = iota
	dashboardSortCPU
	dashboardSortMem
	dashboardSortNet
	dashboardSortModeCount
)

func (s dashboardSortMode) String() string {
	switch s {
	case dashboardSortCPU:
		return "CPU"
	case dashboardSortMem:
		return "memory"
	case dashboardSortNet:
		return "network"
	default:
		return "name"
	}
}

// dashboardSortKey is the value a metric sort mode ranks ctr by, taken from
// the same latest-sample data its row displays: CPU%, memory as a fraction
// of its limit, and current ↓+↑ rate. A container that hasn't been polled
// yet ranks as 0.
func (m Model) dashboardSortKey(ctr domain.Container) float64 {
	history := m.statsHistory[ctr.ID]
	stats := history.lastStats
	switch m.dashboardSort {
	case dashboardSortCPU:
		return statsCPU(stats)
	case dashboardSortMem:
		if stats != nil && stats.MemoryLimit > 0 {
			return float64(stats.MemoryUsage) / float64(stats.MemoryLimit)
		}
	case dashboardSortNet:
		var total uint64
		if n := len(history.NetworkRx); n > 0 {
			total += history.NetworkRx[n-1]
		}
		if n := len(history.NetworkTx); n > 0 {
			total += history.NetworkTx[n-1]
		}
		return float64(total)
	}
	return 0
}

// dashboardSelectedIndex is the highlighted row within shown. The cursor
// follows its container by ID rather than by position, so a re-sort after
// a stats refresh doesn't slide the highlight onto a different container;
// only when that container is no longer listed does it fall back to the
// stored row index.
func (m Model) dashboardSelectedIndex(shown []domain.Container) int {
	if len(shown) == 0 {
		return 0
	}
	if m.dashboardCursorID.ID != "" {
		for i, ctr := range shown {
			if ctr.ID == m.dashboardCursorID {
				return i
			}
		}
	}
	return clamp(m.dashboardCursor, 0, len(shown)-1)
}

// attentionItem is one container the Dashboard's bottom row calls out: a
// stopped, dead, restarting or unhealthy one (anything statusGlyph doesn't
// show as a plain "●"), with the reason in the same words as the summary
// line's counts.
type attentionItem struct {
	name   string
	reason string
	rank   int
}

// dashboardAttentionItems lists every container needing attention, worst
// first (dead, unhealthy, restarting, stopped), then by name. Unlike the
// stopped-only count this replaces, it includes running-but-unhealthy
// containers, so the bottom row can't read "all healthy" while the summary
// line above it counts an UNHEALTHY one.
func (m Model) dashboardAttentionItems() []attentionItem {
	var items []attentionItem
	for _, ctr := range m.snapshotContainers() {
		glyph := statusGlyph(ctr)
		if glyph == "●" {
			continue
		}
		reason := strings.ToLower(dashboardStatusWords[glyph])
		if reason == "" {
			reason = statusText(ctr)
		}
		rank := 4
		switch glyph {
		case "✖":
			rank = 0
		case "!":
			rank = 1
		case "▲":
			rank = 2
		case "○":
			rank = 3
		}
		items = append(items, attentionItem{name: ctr.DisplayName(), reason: reason, rank: rank})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank < items[j].rank
		}
		return items[i].name < items[j].name
	})
	return items
}

// dashboardRunningContainers returns every running container in the
// Dashboard's current order — by stack first when grouping is on, then by
// name or heaviest-first by the chosen metric (name as the tiebreak) —
// plus how many non-running containers exist, matching fleetSummary/
// statusGlyph's own running/not-running split so the Dashboard and
// Problems pane never disagree about what counts as "stopped."
func (m Model) dashboardRunningContainers() (running []domain.Container, stopped int) {
	containers := m.snapshotContainers()
	sort.Slice(containers, func(i, j int) bool {
		if m.dashboardGrouped {
			if gi, gj := dashboardGroupOf(containers[i]), dashboardGroupOf(containers[j]); gi != gj {
				return dashboardGroupLess(gi, gj)
			}
		}
		if m.dashboardSort != dashboardSortName {
			if ki, kj := m.dashboardSortKey(containers[i]), m.dashboardSortKey(containers[j]); ki != kj {
				return ki > kj
			}
		}
		return containers[i].DisplayName() < containers[j].DisplayName()
	})
	for _, ctr := range containers {
		if ctr.IsRunning() {
			running = append(running, ctr)
		} else {
			stopped++
		}
	}
	return running, stopped
}

// dashboardVisiblePlan trims running down to what budget lines can show,
// reserving exactly one of those lines for a "N more" indicator the moment
// it doesn't all fit. With grouping on, each stack's header costs a line
// too, and a header is never left stranded without a container under it.
func dashboardVisiblePlan(running []domain.Container, budget int, grouped bool) (shown []domain.Container, more int) {
	startsGroup := func(i int) bool {
		return grouped && (i == 0 || dashboardGroupOf(running[i-1]) != dashboardGroupOf(running[i]))
	}
	need := 0
	for i := range running {
		need++
		if startsGroup(i) {
			need++
		}
	}
	if need <= budget {
		return running, 0
	}
	limit, used := max(0, budget-1), 0
	for i := range running {
		cost := 1
		if startsGroup(i) {
			cost++
		}
		if used+cost > limit {
			break
		}
		used += cost
		shown = running[:i+1]
	}
	return shown, len(running) - len(shown)
}

// dashboardBodyPlan is the single source of truth for which running
// containers dashboardOverlay shows, how many are hidden behind "N more",
// and which body-content line (0-based, before the blank+hints lines
// RenderSoftBody appends) ends up holding the bottom status row — shared
// by dashboardOverlay's render and dashboardHitTest's mouse mapping so
// the two can never disagree about which line is which.
func (m Model) dashboardBodyPlan() (shown []domain.Container, more, stopped, statusLineIdx, totalLines int) {
	running, stopped := m.dashboardRunningContainers()
	budget := m.dashboardListBudget()
	shown, more = dashboardVisiblePlan(running, budget, m.dashboardGrouped)
	statusLineIdx = m.dashboardHeaderLineCount() + len(m.dashboardListLines(shown))
	if more > 0 || len(shown) == 0 {
		statusLineIdx++
	}
	totalLines = statusLineIdx + 1
	return shown, more, stopped, statusLineIdx, totalLines
}

// dashboardOverlay renders the full fleet dashboard: four stat cards (CPU,
// MEM, NET, FLEET — or, on a small terminal, a one-line summary with gauges
// and a heat ribbon, see dashboardUsesCards), a column header, one row per
// running container (under a header per stack when grouped), and a bottom
// row that names whatever needs attention (see dashboardProblemsRow) —
// deliberately sized far wider than every other overlay (m.width-4 instead
// of the usual m.width-8-ish cap) since the point of this screen is
// showing as much of the fleet at once as is still comfortable to scan,
// not stretching every rule and row across huge monitors.
func (m Model) dashboardOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := dashboardPanelWidth(m.width)
	contentWidth := width - 4
	summary := m.fleetSummary()
	attention := m.dashboardAttentionItems()

	// age counts pulse frames (150ms each) since the last poll kicked off —
	// drives the post-refresh brightening of the cards' borders / the ribbon.
	age := m.statusPulseFrame - m.dashboardRefreshFrame

	var lines []string
	if m.dashboardUsesCards() {
		for _, card := range m.dashboardCards(renderer, summary, attention, age, contentWidth) {
			lines = append(lines, dashboardPadLine(renderer, card, contentWidth))
		}
	} else {
		lines = append(lines,
			dashboardPadLine(renderer, m.dashboardSummaryLine(renderer, summary, contentWidth), contentWidth),
			dashboardPadLine(renderer, m.dashboardFleetSparkRow(renderer, summary, contentWidth), contentWidth),
			m.dashboardMoodStrip(renderer, summary, age, contentWidth),
		)
	}
	lines = append(lines, dashboardPadLine(renderer, m.dashboardHeaderRow(renderer, contentWidth), contentWidth))

	shown, more, _, _, _ := m.dashboardBodyPlan()
	cursor := m.dashboardSelectedIndex(shown)
	for _, line := range m.dashboardListLines(shown) {
		if line.isHeader() {
			lines = append(lines, dashboardPadLine(renderer, m.dashboardGroupRow(renderer, line.group, contentWidth), contentWidth))
			continue
		}
		selected := m.dashboardCursorActive && line.index == cursor
		lines = append(lines, dashboardPadLine(renderer, m.dashboardRow(renderer, shown[line.index], contentWidth, selected, line.index%2 == 1), contentWidth))
	}
	switch {
	case more > 0:
		lines = append(lines, dashboardPadLine(renderer, renderer.Styles.DetailMeta.Render(fmt.Sprintf("▼ %d more running container(s)", more)), contentWidth))
	case len(shown) == 0:
		lines = append(lines, dashboardPadLine(renderer, renderer.Styles.DetailMeta.Render("No running containers."), contentWidth))
	}
	lines = append(lines, dashboardPadLine(renderer, m.dashboardProblemsRow(renderer, attention, m.statusPulseFrame, contentWidth), contentWidth))

	group := "group"
	if m.dashboardGrouped {
		group = "ungroup"
	}
	content := renderer.RenderSoftBody(width, strings.Join(lines, "\n")+"\n\n"+
		renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "esc/d/q", Label: "close"},
			tideui.SoftHint{Key: "↑↓/jk", Label: "select"},
			tideui.SoftHint{Key: "enter", Label: "open"},
			tideui.SoftHint{Key: "s", Label: "sort: " + m.dashboardSort.String()},
			tideui.SoftHint{Key: "g", Label: group},
			tideui.SoftHint{Key: "←→", Label: "graph style"},
		))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "whatthedock", Title: "dashboard", Content: content, Width: width})
	return &overlay
}

// dashboardHitTest maps a mouse click's screen coordinates back to a
// container row index (or the bottom status row). Rather than
// hand-deriving where tideui centers the overlay's box on screen (the
// app's own topbar can wrap onto a second line depending on host name/
// project-count text length, which shifts everything below it by a row
// in a way that isn't knowable without actually measuring it), this
// re-renders the real view and locates the box's own top border by its
// title text — the exact same chrome RenderSoftPanel/RenderSoftBody (see
// that module's soft_panel.go) build around dashboardBodyPlan's lines, so
// the offsets below only need to account for what comes *after* that
// anchor, not everything above it.
func (m Model) dashboardHitTest(msg tea.MouseMsg) (rowIndex int, isStatusRow, ok bool) {
	shown, _, _, statusLineIdx, _ := m.dashboardBodyPlan()
	panelWidth := dashboardPanelWidth(m.width)
	contentWidth := panelWidth - 4

	boxTop, boxLeft := -1, -1
	for y, line := range strings.Split(m.View(), "\n") {
		plain := ansi.Strip(line)
		if idx := strings.Index(plain, "whatthedock · dashboard"); idx >= 0 {
			boxTop = y
			boxLeft = strings.Index(plain, "╭")
			break
		}
	}
	if boxTop < 0 || boxLeft < 0 {
		return 0, false, false
	}
	bodyTop := boxTop + 2   // top border line + RenderSoftBody's blank top pad
	bodyLeft := boxLeft + 3 // border(1) + RenderSoftBody's own left pad(2)

	if msg.X < bodyLeft || msg.X >= bodyLeft+contentWidth {
		return 0, false, false
	}
	y := msg.Y - bodyTop
	header := m.dashboardHeaderLineCount()
	lines := m.dashboardListLines(shown)
	switch {
	case y >= header && y < header+len(lines):
		if line := lines[y-header]; !line.isHeader() {
			return line.index, false, true
		}
		return 0, false, false // a stack header isn't a clickable row
	case y == statusLineIdx:
		return 0, true, true
	}
	return 0, false, false
}

const dashboardMaxOverlayWidth = 160
const dashboardMaxPanelWidth = dashboardMaxOverlayWidth - 2

func dashboardPanelWidth(screenWidth int) int {
	return min(dashboardMaxPanelWidth, max(70, screenWidth-4))
}

// dashboardPadLine is the belt-and-suspenders fix for a bug reported live
// twice: every line dashboardOverlay builds is supposed to end up exactly
// contentWidth visible columns wide (dashboardColumnsFor's own width math
// is meant to guarantee that), but any drift between that math and what a
// row/line actually renders — even a column or two — leaves a gap on the
// right with no explicit background, which showed up as a stray,
// wrong-colored strip on a real terminal (most visibly a persistent
// vertical band down the right edge of the whole container list). Rather
// than keep chasing exact-width arithmetic across several column-budget
// functions, every line gets measured (ansi.Strip, so this works whether
// the line is pure plain text or already carries other segments' own
// embedded ANSI) and explicitly padded with the panel's own background to
// reach exactly width — so even if the width math is ever off again, the
// gap is never left unstyled.
func dashboardPadLine(renderer tideui.Renderer, line string, width int) string {
	if pad := width - len([]rune(ansi.Strip(line))); pad > 0 {
		bg := renderer.Styles.Theme.Bg
		fg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
		line += lipgloss.NewStyle().Background(bg).Foreground(fg).Render(strings.Repeat(" ", pad))
	}
	return line
}

const dashboardDividerMaxWidth = 120

// dashboardMoodFlashFrames is how many 150ms pulse frames the mood strip
// stays visibly brightened after a poll kicks off — ~4 frames ≈ 0.6s, a
// quick heartbeat rather than a strobe.
const dashboardMoodFlashFrames = 4

// dashboardMoodStrip replaces the Dashboard's old flat divider with a
// heat-toned ribbon: same centered, width-capped rule geometry, but every
// dash is tinted from fleet-green up through amber/red by the fleet's
// single hottest signal (summary.peakPressure — see heatColorFrom and
// dashboardMemColor's shared activePalette.OK identity), with a faint white
// centre sheen so the bar reads as a lit seam rather than a painted line.
// For the first dashboardMoodFlashFrames pulse frames after a poll starts
// (age), the whole ribbon lifts toward white — a calm "the fleet just
// refreshed" pulse that costs nothing when nothing is happening.
func (m Model) dashboardMoodStrip(renderer tideui.Renderer, summary dashboardSummary, age, width int) string {
	ruleWidth := min(width, dashboardDividerMaxWidth)
	left := max(0, (width-ruleWidth)/2)
	right := max(0, width-ruleWidth-left)
	bg := renderer.Styles.Theme.Bg
	pad := lipgloss.NewStyle().Background(bg)

	base := string(heatColorFrom(lipgloss.Color(activePalette.OK), summary.peakPressure/100)) // heatColorFrom clamps t
	flash := 0.0
	if age >= 0 && age < dashboardMoodFlashFrames {
		flash = (1 - float64(age)/float64(dashboardMoodFlashFrames)) * 0.4
	}

	var b strings.Builder
	b.WriteString(pad.Render(strings.Repeat(" ", left)))
	for i := 0; i < ruleWidth; i++ {
		centre := 0.0
		if ruleWidth > 1 {
			centre = 1 - math.Abs(float64(i)/float64(ruleWidth-1)*2-1)
		}
		col := lerpHexColor(base, "#ffffff", centre*0.12+flash)
		b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(lipgloss.Color(col)).Render("─"))
	}
	b.WriteString(pad.Render(strings.Repeat(" ", right)))
	return b.String()
}

// dashboardFleetSparkRow is the aggregate line under the summary numbers:
// a live CPU gauge and a NET sparkline, built from the header's own
// poll-cadence rings (m.fleetCPUHistory / m.fleetNetHistory, filled by
// appendFleetHistory). Collapses to CPU-only, then to nothing, as width
// runs out.
//
// CPU is gauged against real host capacity — summary.cpuCores*100 — not
// against its own running history max. totalCPU is a *sum* of per-core-
// normalized container percentages (see dashboardSummaryLine's cpuText
// doc comment), so it has no 0-100 ceiling of its own: a dozen ordinary
// containers trivially sum past 100. Scaling it against its own max
// instead pinned the bar at 100% on every frame, since the newest sample
// is almost always at or near that max, and grading its *color* on the
// absolute 0-100 scale painted it permanently red for any fleet summing
// past 90 — the exact "alarming a normal metric" failure this redesign
// exists to avoid. Against cpuCores*100 the reading finally means
// something real: "the fleet is using this much of the machine".
//
// NET stays a sparkline: byte rates are already absolute (100 MB/s is
// 100 MB/s no matter how many containers produced it), so summing them
// is meaningful and dashboardNetSpark's own grading still holds.
func (m Model) dashboardFleetSparkRow(renderer tideui.Renderer, summary dashboardSummary, width int) string {
	bg := renderer.Styles.Theme.Bg
	label := renderer.Styles.DetailMeta.Copy().Background(bg)
	value := lipgloss.NewStyle().Background(bg).Foreground(styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg))

	cpuGauge := func(w int) string {
		return renderCPUGauge(renderer, statGraph{values: m.fleetCPUHistory}, summary.cpuCores*100, w, bg)
	}
	// MEM is a fill gauge of fleet memory against the host's capacity (see
	// dashboardSummary.memLimit), not a trend: memory is a level, not a rate.
	memGauge := func(w int) string {
		return renderCPUGauge(renderer, statGraph{values: []float64{float64(summary.memUsed)}}, float64(summary.memLimit), w, bg)
	}
	netSpark := func(w int) string { return m.fleetNetSpark(renderer, w, bg) }

	// Full row: "CPU " + gauge + " 12.3%" + "  MEM " + gauge + " 19%" +
	// "  NET " + spark — 28 fixed columns, the rest split three ways. The
	// values sit beside the bars so a glance reads both "how full" and "how
	// much". Drop MEM (and the values), then NET, then the whole row, as the
	// panel narrows.
	if each := (width - 28) / 3; each >= dashboardMinSparkW {
		cpuVal, memVal := "n/a", "n/a"
		if summary.cpuCores > 0 {
			cpuVal = fmt.Sprintf("%.1f%%", summary.totalCPU/summary.cpuCores)
		}
		if summary.memLimit > 0 {
			memVal = fmt.Sprintf("%.0f%%", float64(summary.memUsed)/float64(summary.memLimit)*100)
		}
		return label.Render("CPU ") + cpuGauge(each) + value.Render(" "+rightAlignRunes(cpuVal, 6)) +
			label.Render("  MEM ") + memGauge(each) + value.Render(" "+rightAlignRunes(memVal, 4)) +
			label.Render("  NET ") + netSpark(each)
	}
	// "CPU " (4) + spark + "   NET " (7) + spark.
	if each := (width - 11) / 2; each >= dashboardMinSparkW {
		return label.Render("CPU ") + cpuGauge(each) + label.Render("   NET ") + netSpark(each)
	}
	if width-4 >= dashboardMinSparkW {
		return label.Render("CPU ") + cpuGauge(width-4)
	}
	return label.Render("")
}

// dashboardSummaryLine is the Dashboard's header: status counts (running
// always shown; stopped/dead/restarting/unhealthy only when non-zero, and
// colored via the exact same statusLegendEntries palette as the tree/
// Problems pane) followed by aggregate CPU/RAM/network. CPU and RAM stay
// neutral text unless the fleet-wide aggregate actually crosses
// dashboardWarnPct/dashboardCritPct (see that constant's doc comment).
// Status counts are never dropped for space — the panel floors at 70
// columns wide (66 of content), which is always enough room for them —
// but CPU/RAM/network are appended only while they still fit, in that
// priority order, so a narrow terminal loses the least-important
// information first instead of overflowing or wrapping mid-panel.
func (m Model) dashboardSummaryLine(renderer tideui.Renderer, summary dashboardSummary, width int) string {
	baseFg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
	bg := renderer.Styles.Theme.Bg
	plain := lipgloss.NewStyle().Background(bg).Foreground(baseFg)
	sep := plain.Render("   ")

	type segment struct {
		rendered string
		plain    string
	}

	var counts []segment
	for _, entry := range statusLegendEntries() {
		count := summary.counts[entry.glyph]
		if entry.glyph != "●" && count == 0 {
			continue
		}
		text := fmt.Sprintf("%s %d %s", entry.glyph, count, dashboardStatusWords[entry.glyph])
		// See dashboardRow's doc comment on its own glyph: foregroundSpan
		// never sets a background, so each count+glyph pair needs its own
		// explicit outer Background wrap here too, or it falls through to
		// the terminal's default the moment the preceding separator's own
		// Render call resets — reported live as the summary counts having
		// the wrong background.
		counts = append(counts, segment{
			rendered: lipgloss.NewStyle().Background(bg).Render(foregroundSpan(text, entry.color, baseFg, false)),
			plain:    text,
		})
	}

	// totalCPU is a *sum* of each running container's own CPUPercent (see
	// fleetSummary), not a value bounded to 0-100 the way a single
	// container's CPU% or RAM's used/limit fraction is — a fleet of a
	// dozen ordinary containers can trivially sum past 70-90 without any
	// of them individually being hot. Applying dashboardThresholdColor to
	// it would flag amber/red for a perfectly healthy fleet just because
	// it has several containers, which is exactly the "alarming a normal
	// metric" failure mode this redesign is trying to avoid — so the
	// aggregate stays neutral here even though the per-row CPU number
	// (a real single-container percentage) does use the threshold.
	// With a known core count the fleet figure is the share of the whole
	// machine in use (matching the gauge beneath it), not the raw sum of
	// per-core percentages, which reads as a tiny number on a big host.
	cpuText := fmt.Sprintf("CPU %.1f%%", summary.totalCPU)
	if summary.cpuCores > 0 {
		cpuText = fmt.Sprintf("CPU %.1f%% of %.0f cores", summary.totalCPU/summary.cpuCores, summary.cpuCores)
	}
	cpuSeg := segment{rendered: plain.Render(cpuText), plain: cpuText}

	ramColor := baseFg
	if summary.memLimit > 0 {
		ramColor = dashboardThresholdColor(float64(summary.memUsed)/float64(summary.memLimit)*100, baseFg)
	}
	ramText := "RAM " + formatMemFraction(summary.memUsed, summary.memLimit)
	ramSeg := segment{rendered: lipgloss.NewStyle().Background(bg).Foreground(ramColor).Render(ramText), plain: ramText}

	netText := fmt.Sprintf("↓%s ↑%s", formatCompactBytes(summary.netRxRate), formatCompactBytes(summary.netTxRate))
	netSeg := segment{rendered: plain.Render(netText), plain: netText}

	var parts []string
	lineWidth := 0
	for _, s := range counts {
		if lineWidth > 0 {
			parts = append(parts, sep)
			lineWidth += 3
		}
		parts = append(parts, s.rendered)
		lineWidth += lipgloss.Width(s.plain)
	}
	for _, s := range []segment{cpuSeg, ramSeg, netSeg} {
		add := lipgloss.Width(s.plain) + 3
		if lineWidth+add > width {
			continue
		}
		parts = append(parts, sep, s.rendered)
		lineWidth += add
	}
	return ansi.Truncate(strings.Join(parts, ""), width, "")
}

func formatMemFraction(used, limit uint64) string {
	if limit == 0 {
		return formatBytes(used)
	}
	return formatBytes(used) + " / " + formatBytes(limit)
}

// dashboardTier picks how much visual detail a container row can afford:
// narrow terminals get bare numbers, medium adds a CPU sparkline and a
// memory meter, wide splits network into separate down/up columns with
// their own trends. The breakpoints were chosen (and tested) against
// roughly the 90/110/140/180-column terminals this redesign's test matrix
// calls out.
type dashboardTier int

const (
	dashboardTierNarrow dashboardTier = iota
	dashboardTierMedium
	dashboardTierWide
)

const (
	dashboardNarrowBreak = 90
	dashboardMediumBreak = 130
)

func dashboardTierFor(width int) dashboardTier {
	switch {
	case width < dashboardNarrowBreak:
		return dashboardTierNarrow
	case width < dashboardMediumBreak:
		return dashboardTierMedium
	default:
		return dashboardTierWide
	}
}

// dashboardColumns computes the widths dashboardHeaderRow and dashboardRow
// both share, so header labels can never drift out of alignment with the
// numbers/graphics they label (see TestDashboardHeaderRowAlignsWithRowNumbers).
// A zero-value *Width field means "that visualization is dropped, number
// only" — dashboardTierNarrow zeroes all three; medium adds cpuSparkW/
// memMeterW; wide adds netSparkW and splits net into two columns.
type dashboardColumns struct {
	tier        dashboardTier
	nameWidth   int
	pctWidth    int
	cpuSparkW   int
	memMeterW   int
	upW         int // uptime column; 0 when the row has no room for it
	restartW    int // restart-count column; shown together with upW
	netColWidth int // combined "↓X ↑Y" width, used when !splitNet
	netSparkW   int // per-direction trend width, used when splitNet
	splitNet    bool
}

const (
	dashboardRailWidth   = 2 // selection marker (tideui.Renderer.SoftRail)
	dashboardPctWidth    = 6 // "100.0%"
	dashboardMeterWidth  = 10
	dashboardNetNumWidth = 6 // e.g. "46.1K", "348B" — no "/s", the ↓/↑ glyph already implies "rate"
	dashboardMinSparkW   = 6
	dashboardColGap      = 2
)

const (
	dashboardUpWidth      = 4 // "36h", "11mo"
	dashboardRestartWidth = 4 // "↻12", "↻99+"
	// dashboardMetaWidth is what the UP + RST columns cost a row, gaps
	// included. They're only shown when the sparklines still get their
	// minimum width afterwards.
	dashboardMetaWidth = dashboardUpWidth + dashboardColGap + dashboardRestartWidth + dashboardColGap
)

// dashboardNarrowBaseline/dashboardMediumBaseline/dashboardWideBaseline
// are each tier's fixed (non-sparkline) row width, hand-derived to match
// dashboardRow's actual construction exactly — see that function's own
// doc comment for the full column-by-column accounting. Any drift between
// these constants and dashboardRow's real layout can only make a row
// *narrower* than its budget (dashboardPadLine then pads the gap), never
// wider — dashboardRow's own trailing ansi.Truncate is the hard backstop
// against ever exceeding width — and TestDashboardRowNeverExceedsWidth
// checks the real, rendered output directly rather than trusting this
// arithmetic in isolation.
const (
	dashboardNarrowBaseline = dashboardPctWidth + dashboardColGap + dashboardPctWidth + dashboardColGap
	dashboardMediumBaseline = dashboardPctWidth + dashboardColGap + dashboardColGap + dashboardPctWidth + dashboardColGap + dashboardMeterWidth + dashboardColGap + (2*(1+dashboardNetNumWidth) + 1)
	dashboardWideBaseline   = dashboardPctWidth + dashboardColGap + dashboardColGap + dashboardPctWidth + dashboardColGap + dashboardMeterWidth + dashboardColGap + 2*(1+1+dashboardNetNumWidth) + 1 + 3 + 1
)

// dashboardColumnsFor's fixed prefix must equal exactly what dashboardRow
// spends before its three metric columns start — the selection rail, the
// name column, a gap, the glyph itself, and a gap. A mismatch here
// previously left every row a few columns short of the panel's actual
// width; combined with dashboardPadLine (the belt-and-suspenders fix for
// that class of bug generally) this keeps the columns as wide as the
// terminal actually allows instead of leaving width on the table.
func (m Model) dashboardColumnsFor(width int) dashboardColumns {
	tier := dashboardTierFor(width)
	nameWidth := 22
	if tier == dashboardTierWide {
		nameWidth = 30 // room for stack-prefixed names like "monitoring-prometheus-1"
	}
	fixed := dashboardRailWidth + nameWidth + dashboardColGap + 1 /*glyph*/ + dashboardColGap
	remaining := max(0, width-fixed)

	// Whatever width the fixed columns leave over is handed to the bars and
	// trends rather than left as blank space at the row's right edge: the
	// baselines below are each tier's non-flexible columns, and everything
	// past them is shared out, so a row always spans the panel.
	cols := dashboardColumns{tier: tier, nameWidth: nameWidth, pctWidth: dashboardPctWidth}
	switch tier {
	case dashboardTierNarrow:
		cols.netColWidth = max(8, remaining-dashboardNarrowBaseline)
	case dashboardTierMedium:
		cols.memMeterW = dashboardMeterWidth
		cols.netColWidth = 2*(1+dashboardNetNumWidth) + 1
		spare := remaining - dashboardMediumBaseline
		if spare-dashboardMetaWidth >= dashboardMinSparkW {
			cols.upW, cols.restartW = dashboardUpWidth, dashboardRestartWidth
			spare -= dashboardMetaWidth
		}
		if spare >= dashboardMinSparkW {
			// The CPU gauge and the memory meter share the room, 2:1 — as
			// long as the gauge keeps its minimum width.
			memExtra := spare / 3
			if spare-memExtra < dashboardMinSparkW {
				memExtra = 0
			}
			cols.memMeterW += memExtra
			cols.cpuSparkW = spare - memExtra
		}
	case dashboardTierWide:
		cols.memMeterW = dashboardMeterWidth
		cols.splitNet = true
		spare := max(0, remaining-dashboardWideBaseline)
		if (spare-dashboardMetaWidth)*2/7 >= dashboardMinSparkW {
			cols.upW, cols.restartW = dashboardUpWidth, dashboardRestartWidth
			spare -= dashboardMetaWidth
		}
		// The CPU gauge and both network trends get an equal share, the
		// memory meter half of one; the rounding remainder goes to CPU.
		if share := spare * 2 / 7; share >= dashboardMinSparkW {
			cols.memMeterW += share / 2
			cols.netSparkW = share
			cols.cpuSparkW = spare - 2*share - share/2
		}
	}
	return cols
}

func padRunes(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return string(r[:n])
	}
	return s + strings.Repeat(" ", n-len(r))
}

func rightAlignRunes(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return string(r[:n])
	}
	return strings.Repeat(" ", n-len(r)) + s
}

// truncateEllipsis shortens name to at most width runes, replacing the
// last one with "…" once it doesn't fit — short() elsewhere in this file
// truncates silently, which is fine for the compact IDs/hashes it's used
// for, but a container name cut off mid-word with no indicator reads as a
// rendering bug rather than "there's more here."
func truncateEllipsis(name string, width int) string {
	r := []rune(name)
	if len(r) <= width {
		return name
	}
	if width <= 1 {
		if width <= 0 {
			return ""
		}
		return string(r[:width])
	}
	return string(r[:width-1]) + "…"
}

// dashboardHeaderRow builds "CPU"/"MEM"/"NET" labels positioned to match
// dashboardRow's real column layout exactly: CPU/MEM are right-aligned
// within just pctWidth (where dashboardRow right-aligns its own numbers
// too), leaving any sparkline/meter portion of that column blank —
// labeling the number's own slot, not the whole column. NET is a group
// label over the whole network area (one or two sub-columns) rather than
// per-direction, matching the "Network" column header in the redesign's
// own visual target.
func (m Model) dashboardHeaderRow(renderer tideui.Renderer, width int) string {
	cols := m.dashboardColumnsFor(width)
	bg := renderer.Styles.Theme.Bg
	idle := renderer.Styles.DetailMeta.Copy().Background(bg)
	active := lipgloss.NewStyle().Background(bg).Foreground(styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)).Bold(true)
	// cell styles a pre-padded label bright and bold when its column is the
	// current sort key, dim otherwise.
	cell := func(text string, mode dashboardSortMode) string {
		if m.dashboardSort == mode {
			return active.Render(text)
		}
		return idle.Render(text)
	}
	spaces := func(n int) string { return idle.Render(strings.Repeat(" ", n)) }

	// The sort arrow sits on the label's inner side (before right-aligned
	// CPU/MEM, after left-aligned CONTAINER/NET) so the label text itself
	// stays flush with the numbers it heads.
	nameLabel := "CONTAINER"
	if m.dashboardSort == dashboardSortName {
		nameLabel += " ▲"
	}
	prefix := spaces(dashboardRailWidth) + cell(padRunes(nameLabel, cols.nameWidth), dashboardSortName) +
		spaces(dashboardColGap+1+dashboardColGap)
	if cols.upW > 0 {
		prefix += idle.Render(rightAlignRunes("UP", cols.upW)) + spaces(dashboardColGap) +
			idle.Render(rightAlignRunes("RST", cols.restartW)) + spaces(dashboardColGap)
	}

	cpuLabel := "CPU"
	if m.dashboardSort == dashboardSortCPU {
		cpuLabel = "▼" + cpuLabel
	}
	cpu := cell(rightAlignRunes(cpuLabel, cols.pctWidth), dashboardSortCPU)
	if cols.cpuSparkW > 0 {
		cpu += spaces(dashboardColGap + cols.cpuSparkW)
	}
	memLabel := "MEM"
	if m.dashboardSort == dashboardSortMem {
		memLabel = "▼" + memLabel
	}
	mem := cell(rightAlignRunes(memLabel, cols.pctWidth), dashboardSortMem)
	if cols.memMeterW > 0 {
		mem += spaces(dashboardColGap + cols.memMeterW)
	}
	netWidth := cols.netColWidth
	if cols.splitNet {
		netWidth = 2*(2+dashboardNetNumWidth+1+cols.netSparkW) + 3
	}
	netLabel := "NET"
	if m.dashboardSort == dashboardSortNet {
		netLabel += " ▼"
	}
	// The combined (non-split) net column is right-aligned, so a row's last
	// glyph sits flush with the panel edge however much room the column got.
	net := cell(padRunes(netLabel, netWidth), dashboardSortNet)
	if !cols.splitNet {
		net = cell(rightAlignRunes(netLabel, netWidth), dashboardSortNet)
	}

	return ansi.Truncate(prefix+cpu+spaces(dashboardColGap)+mem+spaces(dashboardColGap)+net, width, "")
}

// dashboardRow renders one running container's line: a selection rail,
// name (ellipsis-truncated if it doesn't fit), state glyph, then CPU/Mem/
// Net built from the same m.statsHistory the single-container Stats pane
// already populates — Dashboard's own polling loop (dashboardRefreshCmd)
// just makes sure history exists for every running container, not only
// the selected one.
//
// CPU and memory deliberately share the same "number, then a small
// visualization" shape (a linear gauge for CPU, a meter for memory) instead
// of the old mismatched "near-empty line vs. huge heatmap" look, and
// every color here comes from dashboardGraphColor's absolute percentage
// cutoffs rather than any per-container relative scale — see
// dashboardWarnPct's doc comment for why that distinction is the point of
// this redesign. Column layout: rail(2) name(nameWidth) gap(2) glyph(1)
// gap(2) [cpuNum(pctWidth) [gap(2) cpuSpark]] gap(2) [memNum(pctWidth)
// [gap(2) memMeter]] gap(2) net — see dashboardNarrowBaseline/
// dashboardMediumBaseline/dashboardWideBaseline for the exact per-tier
// accounting that must stay in sync with this.
//
// Every plain-text segment is rendered through plain (an explicit
// Background+Foreground style), and the whole row is returned with NO
// further Width()-based wrapping applied on top — calling an outer
// Style.Width().Render() on a string that already contains other
// segments' own embedded ANSI resets (glyph, sparklines, the meter)
// mis-measures/reflows it, leaving stretches of the row on whatever
// background the terminal happens to default to instead of the theme's
// own — this was reported live as random-colored boxes in the Mem/Net
// columns on a real terminal. ansi.Truncate at the end is a hard backstop
// against ever exceeding width, independent of the column math above.
func (m Model) dashboardRow(renderer tideui.Renderer, ctr domain.Container, width int, selected, stripe bool) string {
	cols := m.dashboardColumnsFor(width)
	history := m.statsHistory[ctr.ID]
	stats := history.lastStats

	rowBg := renderer.Styles.Theme.Bg
	baseFg := styleForeground(renderer.Styles.DetailBody, renderer.Styles.Theme.Fg)
	// Colour bands: every other row is lifted a touch toward the text
	// colour (zebra striping, so the eye can follow a long row across the
	// gaps), and the selected row is washed toward the theme's accent.
	if stripe {
		rowBg = lipgloss.Color(lerpHexColor(string(rowBg), string(baseFg), 0.05))
	}
	if selected {
		accent := renderer.Styles.Theme.Selected
		if accent == "" {
			accent = renderer.Styles.Theme.BorderFocus
		}
		rowBg = lipgloss.Color(lerpHexColor(string(rowBg), string(accent), 0.22))
	}

	// Hot-row tint: when this container's CPU or memory-of-limit crosses
	// dashboardWarnPct, wash the whole row's background a little toward the
	// same amber/red dashboardThresholdColor its numbers already use, and
	// colour the name to match — so a hot container pulls the eye out of a
	// wall of green rows without needing the cursor on it. Every segment
	// below is styled with rowBg, so tinting it here is all it takes.
	cpuPct := statsCPU(stats)
	hotPct := cpuPct
	if stats != nil && stats.MemoryLimit > 0 {
		hotPct = math.Max(hotPct, float64(stats.MemoryUsage)/float64(stats.MemoryLimit)*100)
	}
	nameFg := baseFg
	if hotPct >= dashboardWarnPct {
		hotColor := dashboardThresholdColor(hotPct, baseFg)
		rowBg = lipgloss.Color(lerpHexColor(string(rowBg), string(hotColor), 0.14))
		nameFg = hotColor
	}
	plain := lipgloss.NewStyle().Background(rowBg).Foreground(baseFg)

	// Selection rail: a left-edge "▌" marker, on top of the row's accent
	// wash (see above). SoftRail keeps its own 2-cell width, so
	// dashboardRailWidth's column math stays valid.
	rail := renderer.SoftRail(selected, rowBg)
	// foregroundSpan only ever sets foreground (see its own doc comment) —
	// it's meant to sit inside one continuous outer-styled Render call,
	// not standalone between independently-`.Render()`ed segments the way
	// this row composes everything. Each of those independent Render
	// calls emits its own trailing reset, so without this explicit outer
	// Background wrap the glyph's cell falls through to the terminal's
	// own default background the moment the segment before it resets —
	// reported live as the status glyphs having the wrong background
	// color.
	glyph := lipgloss.NewStyle().Background(rowBg).Render(foregroundSpan(statusGlyph(ctr), inspectorStatusColor(ctr), baseFg, false))
	name := lipgloss.NewStyle().Background(rowBg).Foreground(nameFg).Render(padRunes(truncateEllipsis(ctr.DisplayName(), cols.nameWidth), cols.nameWidth))

	cpuNum := lipgloss.NewStyle().Background(rowBg).Foreground(dashboardGraphColor(cpuPct)).
		Render(rightAlignRunes(fmt.Sprintf("%.1f%%", cpuPct), cols.pctWidth))
	cpuPart := cpuNum
	if cols.cpuSparkW > 0 {
		cpuPart += plain.Render("  ") + dashboardGraph(renderer, m.settings.GraphStyle, dashboardCPUSeries(stats, history), cols.cpuSparkW, rowBg)
	}

	memPct, hasLimit, memText := 0.0, false, "n/a"
	switch {
	case stats != nil && stats.MemoryLimit > 0:
		memPct = float64(stats.MemoryUsage) / float64(stats.MemoryLimit) * 100
		hasLimit = true
		memText = fmt.Sprintf("%.1f%%", memPct)
	case stats != nil:
		memText = formatCompactBytes(stats.MemoryUsage)
	}
	memNumStyle := plain
	if hasLimit {
		memNumStyle = lipgloss.NewStyle().Background(rowBg).Foreground(dashboardMemColor(memPct))
	}
	memPart := memNumStyle.Render(rightAlignRunes(memText, cols.pctWidth))
	if cols.memMeterW > 0 {
		memPart += plain.Render("  ") + dashboardGraph(renderer, m.settings.GraphStyle, dashboardMemSeries(stats, history), cols.memMeterW, rowBg)
	}

	var rx, tx uint64
	if len(history.NetworkRx) > 0 {
		rx = history.NetworkRx[len(history.NetworkRx)-1]
	}
	if len(history.NetworkTx) > 0 {
		tx = history.NetworkTx[len(history.NetworkTx)-1]
	}

	var netPart string
	if cols.splitNet {
		down := plain.Render("↓ ") + lipgloss.NewStyle().Background(rowBg).Foreground(dashboardNetGraphColor(rx)).
			Render(rightAlignRunes(formatCompactBytes(rx), dashboardNetNumWidth))
		up := plain.Render("↑ ") + lipgloss.NewStyle().Background(rowBg).Foreground(dashboardNetGraphColor(tx)).
			Render(rightAlignRunes(formatCompactBytes(tx), dashboardNetNumWidth))
		netPart = down + plain.Render(" ") + dashboardGraph(renderer, m.settings.GraphStyle, dashboardNetSeries(history.NetworkRx, history.maxNetwork), cols.netSparkW, rowBg) +
			plain.Render("   ") + up + plain.Render(" ") + dashboardGraph(renderer, m.settings.GraphStyle, dashboardNetSeries(history.NetworkTx, history.maxNetwork), cols.netSparkW, rowBg)
	} else {
		combined := fmt.Sprintf("↓%s ↑%s", formatCompactBytes(rx), formatCompactBytes(tx))
		netPart = plain.Render(rightAlignRunes(combined, cols.netColWidth))
	}

	// Uptime and restart count sit between the glyph and the metrics, when
	// the row has room (see dashboardColumnsFor).
	metaPart := ""
	if cols.upW > 0 {
		dim := lipgloss.NewStyle().Background(rowBg).Foreground(renderer.Styles.Theme.Dimmed)
		restartText, restartStyle := "", dim
		if count, known := m.dashboardRestartCount(ctr); known {
			switch {
			case count == 0:
				restartText = "–"
			case count > 99:
				restartText, restartStyle = "↻99+", lipgloss.NewStyle().Background(rowBg).Foreground(activePalette.Bad).Bold(true)
			default:
				color := activePalette.Warn
				if count >= 5 {
					color = activePalette.Bad
				}
				restartText, restartStyle = fmt.Sprintf("↻%d", count), lipgloss.NewStyle().Background(rowBg).Foreground(color).Bold(true)
			}
		}
		metaPart = dim.Render(rightAlignRunes(compactUptime(ctr.Status), cols.upW)) + plain.Render("  ") +
			restartStyle.Render(rightAlignRunes(restartText, cols.restartW)) + plain.Render("  ")
	}

	row := rail + name + plain.Render("  ") + glyph + plain.Render("  ") + metaPart +
		cpuPart + plain.Render("  ") + memPart + plain.Render("  ") + netPart
	return ansi.Truncate(row, width, "")
}

// cpuGaugeOneCore is a single container's gauge capacity. Container CPU%
// is normalized so 100 means one full core, so this is "one core's
// worth" — a container pegging a whole core reads as a full bar,
// regardless of how many cores the host has.
const cpuGaugeOneCore = 100.0

// renderCPUGauge draws the Dashboard's CPU look — its per-container
// column and its fleet aggregate line: a single bar that grows left to
// right with the latest CPU%, against a fixed capacity, with a dim gray
// "hint" track (the "─" remainder) showing the rest of the range ahead of
// the fill, so the eye sees both "how full" and "how much room is left" at
// once, the way a fuel gauge's empty track does.
//
// This is Dashboard-only. The single-container Stats pane renders CPU as
// an ordinary sparkline through renderSparkline like every other row
// there, following whatever Graph style is set — the Dashboard is the
// at-a-glance "how loaded is this box" screen where a fill reading is the
// point, while the Stats pane is the per-container history view where the
// shape over time is.
//
// capacity is the gauge's ceiling and must always be an *external*
// reference — cpuGaugeOneCore for a single container (100 = one full
// core), summary.cpuCores*100 for the fleet aggregate (the whole
// machine). Never pass graph.maxValue or any running max of the data
// itself: a value-over-its-own-max scale pins the bar at 100% on every
// frame, because the newest sample is almost always at or near that max.
// A gauge needs a fixed reference to mean anything. Anything above
// capacity simply saturates the bar, and a capacity of 0 ("unknown",
// e.g. a provider that never reported a core count) renders as the dim
// empty track rather than guessing — the same "unknown, not necessarily
// bad" treatment dashboardMemMeter gives a container with no memory
// limit.
//
// Unlike dashboardGaugeBar (Memory's gauge, and CPU's own old
// single-flat-color version of this), the filled portion isn't painted
// one color derived from the current value — it's painted as the actual
// green→yellow→orange→red gradient sweeping left to right across the
// bar's full 0-100% span, via dashboardGraphColor keyed on each column's
// own position (not the live value), so the gradient always represents
// the fixed 0-100% scale rather than being squeezed into whatever length
// happens to be filled right now. A gauge whose whole fill is one solid
// color looks like a static, "stuck" progress bar no matter how hot it
// gets; sweeping the real gradient across the fill is what makes it read
// as a heat gauge rather than a plain loading bar, and a glance at where
// the fill's leading edge sits in that gradient still tells you how hot
// the current value is, exactly as the flat-color version did.
func renderCPUGauge(renderer tideui.Renderer, graph statGraph, capacity float64, width int, bg lipgloss.Color) string {
	width = max(1, width)
	value := 0.0
	if len(graph.values) > 0 {
		value = graph.values[len(graph.values)-1]
	}
	frac := 0.0
	if capacity > 0 {
		frac = value / capacity
	}
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	filled := clamp(int(frac*float64(width)+0.5), 0, width)
	dim := renderer.Styles.Theme.Dimmed
	if filled <= 0 {
		return lipgloss.NewStyle().Background(bg).Foreground(dim).Render(strings.Repeat("─", width))
	}
	var b strings.Builder
	for i := 0; i < filled; i++ {
		pos := 0.0
		if width > 1 {
			pos = float64(i) / float64(width-1)
		}
		glyph := "━"
		if i == filled-1 && filled < width {
			glyph = "╸"
		}
		b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(dashboardGraphColor(pos * 100)).Bold(true).Render(glyph))
	}
	if filled < width {
		b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(dim).Render(strings.Repeat("─", width-filled)))
	}
	return b.String()
}

// dashboardNetGraphColor grades a byte rate into the Dashboard's own
// continuous heat gradient — heatColorFrom blended from Net's blue
// identity color — landing on the same 32MB/128MB/512MB landmarks the
// single-container Stats pane's byteLevel already uses to decide "how
// hot does this many bytes look" for its Net In/Out and Disk IO rows,
// rather than inventing a second, unrelated scale just for the
// Dashboard, but interpolated continuously between them (see netHeatT)
// instead of jumping in flat steps.
func dashboardNetGraphColor(value uint64) lipgloss.Color {
	return heatColorFrom(activePalette.Alt, netHeatT(value))
}

// netHeatT maps a byte rate to heatColorFrom's [0,1] domain, landing on
// t=0/0.5/0.7/0.9 at 1MB/32MB/128MB/512MB respectively (matching
// byteLevel's cutoffs) but interpolated in log2-byte space between each
// pair of landmarks — bandwidth spans orders of magnitude, so a linear
// byte scale would bunch almost every real-world value near zero.
func netHeatT(value uint64) float64 {
	points := []struct {
		bytes float64
		t     float64
	}{
		{float64(1 << 20), 0.0},
		{float64(32 << 20), 0.5},
		{float64(128 << 20), 0.7},
		{float64(512 << 20), 0.9},
	}
	v := float64(value)
	if v <= points[0].bytes {
		return points[0].t
	}
	logV := math.Log2(v)
	for i := 1; i < len(points); i++ {
		if v <= points[i].bytes {
			lo, hi := math.Log2(points[i-1].bytes), math.Log2(points[i].bytes)
			frac := (logV - lo) / (hi - lo)
			return points[i-1].t + frac*(points[i].t-points[i-1].t)
		}
	}
	return 1.0
}

// dashboardNetSpark draws the fleet-wide network trend — the NET card and
// the compact gauge row — in the chosen Graph style. See dashboardNetSeries
// for how an all-zero window reads as quiet while a lone zero among real
// traffic stays drawn.
func dashboardNetSpark(renderer tideui.Renderer, settings appSettings, graph statGraph, width int, bg lipgloss.Color) string {
	values := make([]uint64, len(graph.values))
	for i, v := range graph.values {
		values[i] = uint64(v)
	}
	return dashboardGraph(renderer, settings.GraphStyle, dashboardNetSeries(values, uint64(graph.maxValue)), width, bg)
}

// dashboardProblemsRow is the Dashboard's bottom status/action row: a
// warning naming how many containers need attention plus a clickable "p
// View problems" hint when any exist (replacing the old easy-to-miss
// inline "+N stopped/dead" text), or a quiet all-clear line when the
// fleet is healthy — deliberately muted even then, so a healthy fleet
// doesn't compete for attention with the rows above it. When there IS
// something wrong the ⚠ line breathes between a dim and a bright amber on
// the shared statusPulseFrame clock (frame) — the same slow pulse the
// connected-status dot uses — so the warning stays alive in peripheral
// vision; a healthy fleet's all-clear line never moves.
func (m Model) dashboardProblemsRow(renderer tideui.Renderer, items []attentionItem, frame, width int) string {
	bg := renderer.Styles.Theme.Bg
	if len(items) == 0 {
		return lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed).Render("✓ All monitored containers healthy")
	}
	noun, verb := "containers", "need"
	if len(items) == 1 {
		noun, verb = "container", "needs"
	}
	pulse := (math.Sin(2*math.Pi*float64(frame)/24) + 1) / 2
	warnColor := lipgloss.Color(lerpHexColor("#7a5c1f", "#f0c674", pulse))
	left := lipgloss.NewStyle().Background(bg).Foreground(warnColor).Bold(true).
		Render(fmt.Sprintf("⚠ %d %s %s attention", len(items), noun, verb))
	action := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Fg).Bold(true).Render("p") +
		lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed).Render("  View problems")
	filler := func(n int) string { return lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", n)) }

	// Name the offenders in whatever room is left between the count and the
	// action, worst first, ending in "+N more" if they don't all fit.
	detail := dashboardAttentionDetail(renderer, items, width-lipgloss.Width(left)-lipgloss.Width(action)-4)
	if detail != "" {
		left += filler(2) + detail
	}
	gap := max(1, width-lipgloss.Width(left)-lipgloss.Width(action))
	return ansi.Truncate(left+filler(gap)+action, width, "")
}

// dashboardAttentionDetail renders "name (reason) · name (reason) · +N more"
// within budget columns, or "" when not even the first name fits. Each
// reason is tinted by severity: red for dead/unhealthy, amber for
// restarting, muted for plainly stopped.
func dashboardAttentionDetail(renderer tideui.Renderer, items []attentionItem, budget int) string {
	const sep = " · "
	sepW := lipgloss.Width(sep)
	moreWidth := func(remaining int) int { return sepW + lipgloss.Width(fmt.Sprintf("+%d more", remaining)) }
	bg := renderer.Styles.Theme.Bg
	dim := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Dimmed)
	nameStyle := lipgloss.NewStyle().Background(bg).Foreground(renderer.Styles.Theme.Fg)
	reasonColor := func(rank int) lipgloss.Color {
		switch rank {
		case 0, 1:
			return activePalette.Bad
		case 2:
			return activePalette.Warn
		default:
			return renderer.Styles.Theme.Dimmed
		}
	}

	var b strings.Builder
	used, shown := 0, 0 // used counts only the names rendered so far
	for i, item := range items {
		width := lipgloss.Width(item.name + " (" + item.reason + ")")
		if shown > 0 {
			width += sepW
		}
		// Keep room for the trailing "+N more" whenever others remain.
		need := used + width
		if remaining := len(items) - i - 1; remaining > 0 {
			need += moreWidth(remaining)
		}
		if need > budget {
			break
		}
		if shown > 0 {
			b.WriteString(dim.Render(sep))
		}
		b.WriteString(nameStyle.Render(item.name))
		b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(reasonColor(item.rank)).Render(" (" + item.reason + ")"))
		used += width
		shown++
	}
	if shown == 0 {
		return ""
	}
	if shown < len(items) {
		b.WriteString(dim.Render(sep + fmt.Sprintf("+%d more", len(items)-shown)))
	}
	return b.String()
}

// aboutContentWidth mirrors the panel-width math in renderOverlay so the
// ember simulation (run in Update, which has no renderer) samples ignition
// at the same columns the view actually draws.
func aboutContentWidth(termWidth int) int {
	return min(82, max(46, termWidth-8)) - 4
}

// aboutBackground is the About screen's fixed, very dark gray surface. Unlike
// every other overlay, About deliberately ignores the active theme's modal
// background so its logo/starfield/ship animation always reads the same way.
var aboutBackground = lipgloss.Color("#141414")

func (m Model) aboutText(renderer tideui.Renderer, width int) string {
	// Every cell — including blanks and the row's own right-padding — gets
	// an explicit background. About pins that to aboutBackground rather than
	// the theme's panel body so the screen stays a consistent very dark gray
	// in every theme (light ones included, where a themed background would
	// wash the animation out).
	bg := aboutBackground
	logo := aboutLogo()
	rows := len(logo)
	lines := make([]string, 0, rows)
	for row, line := range logo {
		cells := spotlightRowCells(line, row, rows, width, m.aboutSpotlights, m.aboutFrame)
		lines = append(lines, lipgloss.NewStyle().Width(width).Background(bg).Render(renderCells(cells, bg)))
	}
	return strings.Join(lines, "\n")
}

// aboutTagline is the slogan shown under the logo — a play on both meanings
// of "ship": the container kind and the idiom.
const aboutTagline = "Get Your Ship Together"

// aboutExtras renders the tagline and the sinking-ship storm animation
// beneath the logo. The ship starts only once spotlightRowCells' own reveal
// (search + converge + expand) has finished, so it doesn't compete with the
// logo animation for attention. Every style here carries its own explicit
// Background rather than relying on an outer wrap to fill the gaps — an
// outer Width/Background only paints padding it appends itself, not the
// interior of content that already carries its own embedded ANSI resets
// (the same bug this session already hit and fixed in the ember/burn
// reveal, the stats graphs, and the Ripple editor).
func (m Model) aboutExtras(renderer tideui.Renderer, width int) string {
	bg := aboutBackground
	blank := lipgloss.NewStyle().Width(width).Background(bg).Render("")

	tagline := lipgloss.NewStyle().Width(width).Background(bg).Bold(true).Foreground(lipgloss.Color("#e7b2b2")).
		Render(centerPlainText(aboutTagline, width))

	lines := []string{blank, tagline, blank}
	lines = append(lines, aboutShipRows(width, m.aboutFrame, bg, m.aboutShipStatusText())...)
	return strings.Join(lines, "\n")
}

// aboutShipStatusText is the version line a swimmer writes into their wake
// once the ship animation settles (see overlayAboutSwimmerCells in
// about_ship.go). Update status is deliberately left out — it's already
// checked automatically on startup and shown in Settings, so repeating it
// here would just be stale-by-the-time-you-see-it duplication, not new info.
func (m Model) aboutShipStatusText() string {
	return "Version " + strings.TrimPrefix(m.appVersion, "v")
}

func aboutLogo() []string {
	return []string{
		" __    __ _           _  _____ _             ___           _    ",
		"/ / /\\ \\ \\ |__   __ _| |/__   \\ |__   ___   /   \\___   ___| | __",
		"\\ \\/  \\/ / '_ \\ / _` | __|/ /\\/ '_ \\ / _ \\ / /\\ / _ \\ / __| |/ /",
		" \\  /\\  /| | | | (_| | |_/ /  | | | |  __// /_// (_) | (__|   < ",
		"  \\/  \\/ |_| |_|\\__,_|\\__\\/   |_| |_|\\___/___,' \\___/ \\___|_|\\_\\",
		"                                                                ",
	}
}

// aboutCell is one rune of the about-screen render grid: a glyph plus the
// hex color it should be painted, computed fresh each frame from that
// cell's spotlight illumination.
type aboutCell struct {
	r     rune
	color string
}

func renderCells(cells []aboutCell, bg lipgloss.TerminalColor) string {
	blank := lipgloss.NewStyle().Background(bg).Render(" ")
	var out strings.Builder
	for _, c := range cells {
		if c.r == ' ' || c.color == "" {
			out.WriteString(blank)
			continue
		}
		out.WriteString(colorRune(c.r, c.color, bg))
	}
	return out.String()
}

// burnRevealCells renders one logo row at a given frame, using a
// precomputed per-column ignition delay (see aboutIgnitionOrder) rather
// than a formula, so the flame front follows the randomized connected burn
// spotlightRowCells renders one logo row at the given frame: characters
// lit by a nearby spotlight (search/converge phases) or by the expanding
// reveal from center (expand phase) show a bright highlight color with a
// soft falloff near the beam edge; everything else shows a dim, barely-lit
// base color — echoing the reference effect's "search the text area,
// illuminating characters, before converging... and expanding."
func spotlightRowCells(line string, row, rows, width int, spotlights []aboutSpotlight, frame int) []aboutCell {
	runes := []rune(centerPlainText(line, width))
	cells := make([]aboutCell, len(runes))
	expandStart := aboutSearchFrames + aboutConvergeFrames
	centerRow, centerCol := float64(rows-1)/2, float64(width-1)/2
	for col, r := range runes {
		if r == ' ' {
			cells[col] = aboutCell{r: ' '}
			continue
		}
		var brightness float64
		if frame >= expandStart {
			progress := float64(frame-expandStart) / float64(aboutExpandFrames)
			if progress > 1 {
				progress = 1
			}
			if progress >= 1 {
				brightness = 1
			} else {
				maxRadius := math.Hypot(float64(rows), float64(width)) / 2
				distance := math.Hypot(float64(row)-centerRow, float64(col)-centerCol)
				brightness = spotlightBrightness(distance, progress*maxRadius, aboutBeamFalloff)
			}
		} else {
			for _, sp := range spotlights {
				distance := math.Hypot(float64(row)-sp.row, float64(col)-sp.col)
				if b := spotlightBrightness(distance, aboutBeamRadius, aboutBeamFalloff); b > brightness {
					brightness = b
				}
			}
		}
		cells[col] = aboutCell{r: r, color: spotlightColor(row, rows, brightness)}
	}
	return cells
}

// spotlightBrightness returns 0 (unlit) to 1 (beam center) for a point at
// distance from a beam's center, given the beam's radius and the fraction
// of that radius (falloff) over which brightness fades from full to zero
// near the edge, instead of an abrupt cutoff.
func spotlightBrightness(distance, radius, falloff float64) float64 {
	if distance >= radius || radius <= 0 {
		return 0
	}
	fadeStart := radius * (1 - falloff)
	if distance <= fadeStart || fadeStart <= 0 {
		return 1
	}
	return 1 - (distance-fadeStart)/(radius-fadeStart)
}

// spotlightColor blends a dim unlit base toward spotlightFinalColor's
// row-based highlight by brightness.
func spotlightColor(row, rows int, brightness float64) string {
	const unlit = "#4a4550"
	if brightness <= 0 {
		return unlit
	}
	lit := spotlightFinalColor(row, rows)
	if brightness >= 1 {
		return lit
	}
	return lerpHexColor(unlit, lit, brightness)
}

// spotlightFinalColor mirrors the reference effect's default final
// gradient (purple -> pink -> cream) across the logo's rows, top to bottom.
func spotlightFinalColor(row, rows int) string {
	if rows <= 1 {
		return "#e7b2b2"
	}
	t := float64(row) / float64(rows-1)
	if t <= 0.5 {
		return lerpHexColor("#ab48ff", "#e7b2b2", t*2)
	}
	return lerpHexColor("#e7b2b2", "#fffebd", (t-0.5)*2)
}

func centerPlainText(line string, width int) string {
	runes := []rune(line)
	if width <= len(runes) {
		return line
	}
	left := (width - len(runes)) / 2
	right := width - len(runes) - left
	return strings.Repeat(" ", left) + line + strings.Repeat(" ", right)
}

func colorRune(r rune, color string, bg lipgloss.TerminalColor) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Background(bg).Render(string(r))
}

func lerpHexColor(from string, to string, t float64) string {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	fr, fg, fb := parseHexColor(from)
	tr, tg, tb := parseHexColor(to)
	return fmt.Sprintf("#%02x%02x%02x",
		int(float64(fr)+float64(tr-fr)*t+0.5),
		int(float64(fg)+float64(tg-fg)*t+0.5),
		int(float64(fb)+float64(tb-fb)*t+0.5),
	)
}

func parseHexColor(value string) (int, int, int) {
	value = strings.TrimPrefix(value, "#")
	if len(value) != 6 {
		return 255, 255, 255
	}
	r, _ := strconv.ParseInt(value[0:2], 16, 0)
	g, _ := strconv.ParseInt(value[2:4], 16, 0)
	b, _ := strconv.ParseInt(value[4:6], 16, 0)
	return int(r), int(g), int(b)
}

func formatPorts(ports []domain.Port) string {
	if len(ports) == 0 {
		return ""
	}
	out := make([]string, 0, len(ports))
	for _, port := range ports {
		private := fmt.Sprintf("%d/%s", port.Private, port.Type)
		if port.Public > 0 {
			out = append(out, fmt.Sprintf("%d -> %s", port.Public, private))
		} else {
			out = append(out, private)
		}
	}
	return strings.Join(out, ", ")
}

// formatMounts sorts before rendering — Docker's own inspect.Mounts order
// isn't guaranteed stable between API calls, so without sorting here the
// same container's mount list visibly reshuffled every time its details
// got refetched (a health check event, a routine refresh) with nothing
// having actually changed. Env/Labels (formatList/formatMap, just below)
// already sort for the same reason; this brought Mounts in line with them.
func formatMounts(mounts []domain.Mount) string {
	if len(mounts) == 0 {
		return ""
	}
	out := make([]string, 0, len(mounts))
	for _, mount := range mounts {
		out = append(out, mount.Source+" -> "+mount.Destination)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func formatList(values []string, limit int) string {
	if len(values) == 0 {
		return ""
	}
	values = append([]string(nil), values...)
	sort.Strings(values)
	if len(values) > limit {
		values = append(values[:limit], fmt.Sprintf("... %d more", len(values)-limit))
	}
	return strings.Join(values, "\n")
}

func formatMap(values map[string]string, limit int) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > limit {
		keys = append(keys[:limit], fmt.Sprintf("... %d more", len(keys)-limit))
	}
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(key, "... ") {
			lines = append(lines, key)
			continue
		}
		lines = append(lines, key+"="+values[key])
	}
	return strings.Join(lines, "\n")
}

// formatPullProgress renders one PullProgress update as the single line
// shown in the status bar, e.g. "pulling redis:7 — layer 3f4a2b1c downloading 45%".
func formatPullProgress(image string, p app.PullProgress) string {
	label := "pulling " + image
	if p.ID == "" {
		return label
	}
	id := p.ID
	if len(id) > 12 {
		id = id[:12]
	}
	if p.Total > 0 {
		pct := int(100 * p.Current / p.Total)
		return fmt.Sprintf("%s — layer %s %s %d%%", label, id, p.Status, pct)
	}
	return fmt.Sprintf("%s — layer %s %s", label, id, p.Status)
}

func formatBytes(value uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	size := float64(value)
	unit := 0
	for size >= 1024 && unit < len(units)-1 {
		size /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", size, units[unit])
}

// formatCompactBytes is formatBytes without the space and with single-
// letter units ("14.0M" not "14.0 MiB") — for the Dashboard's per-row
// columns, where dashboardNumWidth is sized for this shorter form, not
// formatBytes' own (that's still used for the wider fleet-summary line
// and the single-container Stats pane, where the extra width is fine).
func formatCompactBytes(value uint64) string {
	units := []string{"B", "K", "M", "G", "T"}
	size := float64(value)
	unit := 0
	for size >= 1024 && unit < len(units)-1 {
		size /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d%s", value, units[unit])
	}
	return fmt.Sprintf("%.1f%s", size, units[unit])
}

func formatRateCompact(value uint64) string {
	return formatCompactBytes(value) + "/s"
}

func short(value string, n int) string {
	return ansi.Truncate(value, n, "…")
}

// columnRatios is the single source of truth for the 3-column layout's
// proportions — used both by View()'s tideui.Layout{ColumnRatios: ...}
// and by leftPaneWidth/centerPaneWidth/rightPaneWidth below, so mouse
// hit-testing and the Tree pane's content-wrap width can never drift out
// of sync with what's actually rendered. They used to each hardcode
// their own copy of the same {3,5,4} fractions independently; expanding
// logs needed a second set of proportions, and duplicating the ratio a
// third time was exactly the kind of drift this collapses instead.
func (m Model) columnRatios() [3]float64 {
	if m.logsExpanded {
		return [3]float64{1, 18, 1} // Tree/Inspector reduced to icon-only slivers
	}
	return [3]float64{3, 5, 4}
}

// paneWidths mirrors tideui's columnSizes (unexported): the three borders'
// columns come off the top before the ratios split the rest. Computing the
// widths any other way (a plain share of m.width) leaves the Inspector's
// content wider than its pane, so its right edge is clipped.
func (m Model) compactLayout() bool {
	return m.width > 0 && m.width < 88
}

func (m Model) paneWidths() [3]int {
	if m.compactLayout() {
		return [3]int{m.width, m.width, m.width}
	}
	r := m.columnRatios()
	total := r[0] + r[1] + r[2]
	available := m.width - 3
	first := int(float64(available) * r[0] / total)
	second := int(float64(available) * r[1] / total)
	return [3]int{max(1, 1+first), max(1, 1+second), max(1, 1+available-first-second)}
}

func (m Model) leftPaneWidth() int   { return m.paneWidths()[0] }
func (m Model) centerPaneWidth() int { return m.paneWidths()[1] }
func (m Model) rightPaneWidth() int  { return m.paneWidths()[2] }

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func alignText(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	leftWidth := lipgloss.Width(left)
	rightWidth := lipgloss.Width(right)
	if rightWidth >= width {
		return ansi.Truncate(right, width, "")
	}
	if leftWidth+rightWidth+1 > width {
		left = ansi.Truncate(left, max(0, width-rightWidth-1), "")
		leftWidth = lipgloss.Width(left)
	}
	gap := max(1, width-leftWidth-rightWidth)
	return left + strings.Repeat(" ", gap) + right
}
