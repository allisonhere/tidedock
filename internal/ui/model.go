package ui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/allisonhere/ripple"
	"github.com/allisonhere/tideui"
	osc52 "github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/catalog"
	"github.com/allisonhere/whatthedock/internal/clipboard"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/templates"
	"github.com/allisonhere/whatthedock/internal/update"
)

type pane int

const (
	paneTree pane = iota
	paneActivity
	paneInspector
)

type activityMode int

const (
	activityLogs activityMode = iota
	activityProblems
	activityStats
)

type overlayMode int

const (
	overlayNone overlayMode = iota
	overlayHelp
	overlayFilter
	overlayLogFilter
	overlayCommandPalette
	overlayThemePicker
	overlaySettings
	overlayCopy
	overlayOpen
	overlaySystems
	overlayCreate
	overlayAbout
	overlayDelete
	overlayReplicate
	overlayUpdate
	overlayAppLog
	overlayChangelog
	overlayDashboard
	overlayEditScope
	overlayDeleteScope
	overlayDeleteStackConfirm
	overlayImageCuration
	overlayNetworkCuration
	overlayVolumeCuration
	overlayComposeCuration
	overlayInspectorDetail
	overlayPaste
	overlayHostPowerConfirm
	overlayHostPowerPassword
	overlayHostPowerProgress
	overlayRestoreComposeConfirm
	overlayRestartPolicy
	overlayResourceLimit
	overlayActivity
	overlayTemplates
)

type createCatalogMode int

const (
	createCatalogList createCatalogMode = iota
	createCatalogRename
	createCatalogDelete
)

type composeCuratorTab int

const (
	composeCuratorRunning composeCuratorTab = iota
	composeCuratorCatalog
)

type composeCuratorMode int

const (
	composeCuratorList composeCuratorMode = iota
	composeCuratorNote
	composeCuratorTags
	composeCuratorAddSource
	composeCuratorBrowse
	composeCuratorPreview
	composeCuratorDeploy
	composeCuratorConflict
	composeCuratorEditFile
	composeCuratorDelete
	composeCuratorGit
	composeCuratorGitPick
	composeCuratorGitUpdate
)

type composeStatusFilter int

const (
	composeStatusAll composeStatusFilter = iota
	composeStatusDraft
	composeStatusSaved
	composeStatusApplied
	composeStatusActive
	composeStatusUnused
	composeStatusArchived
)

type graphStyle int

const (
	graphStyleWave graphStyle = iota
	graphStyleBlocks
	graphStyleBraille
	// graphStyleBars is graphStyleBlocks' same 8-level glyph set with a
	// blank column after every bar (see graphGlyphSpacing) — a spaced-out
	// bar-chart look, distinct from blocks' unbroken sparkline.
	graphStyleBars
	// graphStyleGauge renders the latest value as a single proportional
	// fill bar (renderGaugeBar) instead of a glyph-per-sample history —
	// it doesn't use graphGlyphs for its main rendering path, only as a
	// fallback for the static/no-history cases every style still shares.
	graphStyleGauge
)

type graphColorMode int

const (
	graphColorGradient graphColorMode = iota
	graphColorMetric
	graphColorMono
)

type logColorMode int

const (
	logColorFull logColorMode = iota
	logColorSeverity
	logColorHTTP
	logColorMono
)

// appLogMode controls how much of whatthedock's own internal status-bar
// activity gets recorded into an in-memory buffer viewable via Settings >
// View app log. Error status lines are always kept regardless of this
// setting (see recordAppLog) — off just means routine info-level status
// messages aren't also kept. on adds those info lines, buffer only, for
// this session. save does the same but also appends every kept line to a
// log file on disk (see appLogFilePath), so it survives past the session,
// e.g. for reporting a bug that already scrolled off screen.
type appLogMode int

const (
	appLogOff appLogMode = iota
	appLogOn
	appLogSave
)

// aiProvider identifies which AI service the Problems pane's "analyze with
// AI" action calls (see internal/ai.Provider, which this maps directly
// onto). Custom is a user-supplied OpenAI-compatible base URL, covering
// anything else (a local Ollama server, OpenRouter, Azure OpenAI, ...)
// without a hardcoded name for each one.
type aiProvider int

const (
	aiProviderAnthropic aiProvider = iota
	aiProviderOpenAI
	aiProviderGemini
	aiProviderCustom
)

type logSeverityFilter int

const (
	logSeverityAll logSeverityFilter = iota
	logSeverityErrors
	logSeverityWarnings
	logSeverityInfo
)

type logViewState struct {
	filter string
	level  logSeverityFilter
	scroll int
	follow bool
}

type appSettings struct {
	GraphStyle       graphStyle
	GraphColor       graphColorMode
	LogColor         logColorMode
	LogHealthColor   bool
	ShowDeltas       bool
	CreateVim        bool
	ModalShadow      bool
	StatsRefresh     time.Duration
	DefaultActivity  activityMode
	StartInDashboard bool
	AppLog           appLogMode

	// AI* configure the Problems pane's opt-in "analyze with AI" action —
	// see internal/ai and aiConfig. AIAPIKey is whatthedock's first
	// persisted secret; config.SaveSettings writes 0600 because of it.
	AIProvider aiProvider
	AIModel    string
	AIAPIKey   string
	AIBaseURL  string
}

type rowKind int

const (
	rowProject rowKind = iota
	rowService
	rowContainer
	rowSection
)

type treeRow struct {
	kind      rowKind
	label     string
	project   string
	service   string
	container *domain.Container
	depth     int
	muted     bool
}

type treeRowKey struct {
	valid       bool
	kind        rowKind
	label       string
	project     string
	service     string
	containerID domain.ResourceID
}

type settingsRow struct {
	label  string
	value  string
	kind   settingsRowKind
	action settingsAction
}

type copyRow struct {
	label string
	value string
}

type openKind int

const (
	openKindPort openKind = iota
	openKindMount
)

type openRow struct {
	kind   openKind
	label  string
	value  string
	target string
}

type settingsRowKind int

const (
	settingsRowSetting settingsRowKind = iota
	settingsRowSection
	settingsRowAction
	// settingsRowText and settingsRowSecretText are free-text rows — every
	// other settingsRowSetting row cycles through a fixed set of values
	// (see cycleSetting), but AI model/base URL/API key need arbitrary
	// typed text instead. Selecting one starts inline text editing (see
	// settingsEditingField) rather than cycling. settingsRowSecretText
	// additionally renders its value masked, never as plaintext.
	settingsRowText
	settingsRowSecretText
)

type settingsAction int

const (
	settingsActionNone settingsAction = iota
	settingsActionResetDefaults
	settingsActionCheckUpdate
	settingsActionViewAppLog
	settingsActionViewChangelog
	settingsActionOpenAbout
)

type systemOverlayMode int

const (
	systemModeList systemOverlayMode = iota
	systemModeEdit
	systemModeDelete
)

type systemField int

const (
	systemFieldName systemField = iota
	systemFieldKind
	systemFieldDockerHost
	systemFieldSSHHost
	systemFieldSSHUser
	systemFieldSSHPort
	systemFieldSSHAuth
	systemFieldSSHPassword
	systemFieldRemoteSocket
	systemFieldLocalSocket
)

type providerFactory func(context.Context, config.System) (app.Provider, error)

type Model struct {
	provider        app.Provider
	systemEpoch     uint64
	connectedSystem config.System
	theme           tideui.Theme
	themes          tideui.ThemePicker
	// omarchySig/omarchyWatching back the same signature-based live-follow
	// loop used by the other Tide apps. The resolver only runs after the
	// active palette changes, not on every timer tick.
	omarchySig      string
	omarchyWatching bool

	width  int
	height int
	focus  pane
	mode   activityMode
	// logsExpanded shrinks Tree/Inspector to icon-only slivers and lets
	// the Activity pane fill nearly the whole width — toggled by L while
	// in Logs mode (see columnRatios/renderCollapsedPane). Session-only
	// view state, not persisted — same category as focus/logScroll, not
	// a durable preference.
	logsExpanded bool

	loading        bool
	snapshot       domain.Snapshot
	rows           []treeRow
	cursor         int
	focusedTreeKey treeRowKey
	problemCursor  int
	collapsed      map[string]bool
	// pendingSelectProject/Service is set right after a successful Compose
	// create/adopt, whose createDoneMsg carries no container ID (unlike a
	// standalone create, it's run as an external `docker compose up`, not
	// a Docker API call that hands one back synchronously) — so there's
	// nothing to point focusedTreeKey at yet. The very next snapshotMsg
	// (refreshCmd, dispatched right after) resolves it by matching a
	// container row's project/service instead, so the tree actually jumps
	// to and selects the new service rather than just refreshing its data
	// while leaving selection wherever it happened to be before.
	pendingSelectProject string
	pendingSelectService string
	selectedID           domain.ResourceID
	selected             *domain.Container
	filter               string
	filterDraft          string
	deleteContainer      *domain.Container
	deleteProject        string
	deleteFiles          []string
	inspectorScroll      int
	inspectorCursor      int
	helpScroll           int
	helpCategory         int
	helpRight            bool
	helpSearchActive     bool
	helpSearch           string

	// inspectorDetail* back the Enter-triggered expand/select-to-copy
	// overlay (overlayInspectorDetail, inspector_detail.go) for whichever
	// Inspector row inspectorCursor pointed at when it opened.
	// inspectorDetailEditor is a real ripple.Model (the same editor
	// component the Compose YAML editor uses, editor_area.go) — real vim
	// or plain-mode motions/selection/clipboard for free, kept read-only
	// by handleInspectorDetailKey vetoing anything that would actually
	// change its Value().
	inspectorDetailLabel  string
	inspectorDetailKind   string
	inspectorDetailEditor ripple.Model

	logLines  []string
	logFilter string
	logDraft  string
	logLevel  logSeverityFilter
	logScroll int
	logFollow bool
	logViews  map[domain.ResourceID]logViewState
	logViewID domain.ResourceID
	// stackLogs is the Compose project whose services' logs are merged into
	// logChan/logLines, or "" for the usual single-container log view. It is
	// cleared whenever a container detail load changes what the log pane shows.
	stackLogs         string
	logChan           chan string
	logCancel         context.CancelFunc
	logLoading        bool
	logErr            error
	logReplaceOnDrain bool

	eventChan     <-chan domain.ContainerEvent
	eventCancel   context.CancelFunc
	snapshotDirty bool
	eventBackoff  time.Duration

	stats        *domain.ContainerStats
	statsID      domain.ResourceID
	statsHistory map[domain.ResourceID]statsHistory
	statsLoading bool
	statsErr     error

	status    string
	statusErr bool
	overlay   overlayMode

	// dashboardCursor is the currently highlighted row index within the
	// Dashboard overlay's own visible container list (see
	// dashboardBodyPlan) — reset to 0 each time the overlay opens.
	dashboardCursor int

	// dashboardCursorActive is true once the user has moved the Dashboard
	// cursor (j/k/up/down or the mouse wheel); until then the Dashboard
	// shows no selection highlight at all. Reset to false on open.
	dashboardCursorActive bool

	// dashboardCursorID is the container the cursor is on, so the highlight
	// stays on it when a metric sort reorders rows between refreshes (see
	// dashboardSelectedIndex). Empty until the cursor has been moved.
	dashboardCursorID domain.ResourceID

	// dashboardSort is the Dashboard list's ordering, cycled with "s".
	// It survives closing and reopening the overlay.
	dashboardSort dashboardSortMode

	// dashboardGrouped, toggled with "g", lists the Dashboard's containers
	// under a header per Compose stack. Like dashboardSort it survives
	// closing and reopening the overlay.
	dashboardGrouped bool

	// dashboardMeta caches what the Dashboard has learned from a full
	// inspect of each container (see dashboardMeta), refreshed on a slow
	// timer alongside the stats poll.
	dashboardMeta map[domain.ResourceID]dashboardMeta

	// fleetCPUHistory/fleetNetHistory are the Dashboard header's own
	// aggregate sparkline rings — one sample appended per poll interval
	// from fleetSummary (see appendFleetHistory), capped at the same 24
	// samples as every per-container series. Separate from statsHistory so
	// a container dropping out of the fleet never perturbs the aggregate
	// trend line's own history.
	fleetCPUHistory []float64
	fleetNetHistory []uint64

	// dashboardRefreshFrame stamps m.statusPulseFrame at the moment the
	// Dashboard last kicked off a stats poll — the mood strip brightens
	// for a few pulse frames after each refresh (see dashboardMoodStrip)
	// so a poll lands as a visible heartbeat rather than silently.
	dashboardRefreshFrame int

	// appLogLines is every distinct status-bar message this session, kept
	// when settings.AppLog is on or save (see recordAppLog) — viewable via
	// Settings > View app log (overlayAppLog). appLogFile is the lazily
	// opened handle used only in save mode; appLogScroll is that overlay's
	// own scroll position, same role as helpScroll for the Help overlay.
	appLogLines  []string
	appLogFile   *os.File
	appLogScroll int
	appLogCopied bool

	// changelogScroll is the changelog overlay's scroll position (Settings >
	// View changelog), same role as appLogScroll for the app-log overlay.
	changelogScroll int

	// aboutFromSettings is true while the About screen was opened from
	// Settings > About, so closing it returns there instead of to the main
	// view.
	aboutFromSettings bool

	// lastStatusText/statusSince back the minimum-hold guard in the
	// snapshotMsg handler: an explicit status (success or error) must stay
	// legible for at least statusHoldMinDuration, not just until the next
	// routine refresh happens to land, but it also must not stick around
	// forever once that window has passed — see the snapshotMsg case for
	// how these get used.
	lastStatusText string
	statusSince    time.Time

	commandFilter string
	commandCursor int

	settings       appSettings
	settingsDraft  appSettings
	settingsCursor int
	// settingsPaneFocus is false while the section sidebar has focus and
	// true once the cursor is inside the section's rows. settingsCursor
	// stays a flat index into settingsRows(); the active section is
	// whichever one contains it (see settingsSections).
	settingsPaneFocus bool
	settingsPath      string

	// settingsEditingField is "" when no settings row is being text-edited,
	// otherwise the label of the settingsRowText/settingsRowSecretText row
	// currently open for inline editing (AI model/API key/base URL — the
	// only free-text rows in Settings). settingsEditDraft/settingsEditCursor
	// back that in-progress edit with the same plain string+int cursor
	// approach the Create form's text fields used before they moved to a
	// real embedded editor (createFieldEditor) — Settings' fields haven't
	// been migrated to that yet (see createFieldEditor's own doc comment).
	settingsEditingField string
	settingsEditDraft    string
	settingsEditCursor   int
	systems              []config.System
	activeSystem         string
	systemsCursor        int
	systemMode           systemOverlayMode
	systemDraft          config.System
	systemDraftNew       bool
	// systemDraftPassword holds a keychain-mode system's password only
	// while it's being typed in the Systems overlay — deliberately never
	// added to config.System, so there's no path for it to round-trip
	// through saveSettings/settings.json even by accident. saveSystemDraft
	// writes it to the OS keychain (see internal/systems.StorePassword)
	// and clears it from memory immediately after a successful store.
	// systemDraftHasStoredPassword reflects whether the keychain already
	// has a password for this system's ID, checked once on entering edit
	// mode (or toggling into keychain auth) rather than every render — it
	// lets the idle field show "(stored)" instead of a misleading
	// "(not set)" for an existing entry the user just hasn't retyped.
	systemDraftPassword          string
	systemDraftHasStoredPassword bool
	systemField                  systemField
	systemCursor                 int
	providerFor                  providerFactory
	// storePassword/forgetPassword/passwordFor default to
	// internal/systems' real keychain-backed functions (see
	// NewModelWithProviderFactory) but are swappable fields — same
	// dependency-injection pattern providerFor already uses — so tests
	// never touch a real OS keychain.
	storePassword  func(systemID, password string) error
	forgetPassword func(systemID string) error
	passwordFor    func(systemID string) (string, error)
	// registryLogin/storeRegistryLogin/forgetRegistryLogin are the same kind of
	// swappable keychain seam for saved container-registry logins.
	registryLogin       registry.Login
	storeRegistryLogin  func(host, user, password string) error
	forgetRegistryLogin func(host string) error

	copyCursor int
	openCursor int

	// restartPolicyCursor is the selected option index in overlayRestartPolicy
	// (see restartPolicyOptions) — stored alongside copyCursor/openCursor the
	// same way, reset when the overlay opens.
	restartPolicyCursor int

	// activityLog is the in-memory Docker event history behind overlayActivity
	// (see activity_log.go); activityScroll is the highlighted row, newest = 0.
	activityLog    []activityEntry
	activityScroll int

	// templateList/templateFilter/templateCursor/templateNote back
	// overlayTemplates (see templates_overlay.go).
	templateList   []templates.Template
	templateFilter string
	templateCursor int
	templateNote   string

	// resourceLimitKind is "" when overlayResourceLimit is closed, else "cpu"
	// or "memory" — which Inspector Limits field is being edited. resourceLimitDraft
	// is the raw text being typed, parsed only on apply (see applyResourceLimit).
	resourceLimitKind  string
	resourceLimitDraft string
	resourceLimitErr   string

	createDraft createDraft
	// createField: every site that changes this to a new field (not just
	// re-reading it) must call syncCreateFieldEditor right after — nothing
	// re-seeds createFieldEditor to match the newly-focused field
	// automatically. Every production call site already does this
	// (moveCreateField, openCreateOverlayWithDraft, revalidateCreateField,
	// the Ctrl+O/"o" browse shortcuts); a test that pokes this field
	// directly to simulate navigation needs to call it too, or whatever it
	// then types will go into a stale editor instead of the field it looks
	// like it's editing.
	createField createField
	// createFieldEditor is a real ripple.Model backing whichever free-text
	// create-form field (createField) is currently focused — the same
	// component the Compose YAML editor and Inspector detail use, so these
	// fields get a real terminal cursor, selection, and OS clipboard
	// copy/paste instead of the plain string + spliced "|" caret this used
	// to be. Re-seeded from createDraft's own field value every time focus
	// moves to a (non-choice) field — see syncCreateFieldEditor — never
	// itself the source of truth for the value (createDraft's plain string
	// fields still are, exactly as before).
	createFieldEditor ripple.Model

	createBrowsing    bool
	createBrowseDir   string
	createFiles       []createFileEntry
	createFileCursor  int
	createFileErr     string
	createFileLoading bool

	createCatalogOpen       bool
	createCatalogMode       createCatalogMode
	createCatalogEntries    []catalog.Entry
	createCatalogCursor     int
	createCatalogFilter     string
	createCatalogEdit       string
	createCatalogEditCursor int
	createCatalogErr        string
	catalogDir              string

	createEditingCompose bool
	createEditor         editorArea
	createNotice         string
	createNoticeErr      bool

	// clipboard is the Container Clipboard's yank history (see
	// internal/clipboard) — a plain Model field, so switching m.provider
	// between systems (systemSwitchMsg) leaves it untouched for free; it's
	// never persisted to disk, only for the life of this session.
	clipboard clipboard.DeploymentClipboard
	// pastePlan holds the in-progress paste being reviewed on
	// overlayPaste — nil whenever that overlay isn't open.
	pastePlan *clipboard.PastePlan

	// hostPowerKind is which action overlayHostPowerConfirm/
	// overlayHostPowerPassword concerns — set by openHostPowerConfirm
	// right before opening the confirm overlay, and read again when the
	// password overlay opens later in the same flow (see
	// internal/ui/host_power.go).
	hostPowerKind hostPowerKind
	// hostPowerConfirmInput is the typed confirmation buffer for the
	// shutdown/reboot overlay: the host's own name must be typed to enable
	// the action, so a mis-highlighted palette row can't trigger it with a
	// single keystroke. Hand-rolled []rune for the same reason as the
	// password buffer below.
	hostPowerConfirmInput []rune
	// hostPowerPassword is the in-app sudo password prompt's typed buffer
	// (overlayHostPowerPassword) — never flows into m.status or anything
	// recordAppLog persists; see host_power.go's clearPasswordBuffer for
	// why this is a hand-rolled []rune, not the create-form's field
	// editor.
	hostPowerPassword []rune
	// hostPowerPasswordError is the previous attempt's failure text,
	// shown in the password overlay; empty on the very first prompt.
	hostPowerPasswordError string

	// restoreComposeBase is the base compose file the restore-backup confirm
	// (overlayRestoreComposeConfirm) will restore from its newest snapshot.
	restoreComposeBase string

	aboutFrame      int
	aboutSpotlights []aboutSpotlight

	// statusPulseFrame drives the breathing green dot shown in the status
	// bar in place of the "Docker connected" text once a system is up —
	// ticks continuously for the life of the program (see tickStatusPulse),
	// not scoped to any overlay.
	statusPulseFrame int

	// busy and actionProgress drive progress for long-running actions. Create
	// confirmation renders actionProgressText inside the overlay; actions
	// without a local progress surface mirror it to the status bar. busy is
	// set the moment a long-running action dispatches and cleared when
	// actionDoneMsg/createDoneMsg lands. actionProgress carries latest-wins
	// phase text from commands that can report more than one step.
	busy                  bool
	actionProgress        chan string
	actionProgressText    string
	actionProgressPercent int
	createDoneReady       bool
	createDoneResult      createDoneMsg

	imageItems      []domain.Image
	imageCursor     int
	imageSelected   map[string]bool
	imageLoading    bool
	imageConfirming bool
	imageRemoving   bool
	imageError      string
	imageResult     string

	// Image pull (registry browser) sub-state — see handleImageCurationKey.
	imagePullStage  imagePullStage
	imagePullDraft  string
	imagePullRef    string // repository name being browsed (no tag)
	imagePullTarget string // full ref currently being pulled (for display)
	imagePullTags   []string
	imagePullCursor int
	imagePullErr    string
	imagePullNote   string // one-line confirmation shown on the pull prompt
	// Registry login sub-stage (imagePullLogin): host the login is saved for,
	// the two inputs, and which one has focus (0 username, 1 password).
	imagePullLoginHost  string
	imagePullLoginUser  string
	imagePullLoginPass  string
	imagePullLoginField int

	// Image detail (build history) view — see imageDetailOverlay.
	imageDetailOpen    bool
	imageDetailLoading bool
	imageDetailRef     string // image ID the history was requested for
	imageDetailImage   domain.Image
	imageDetailLayers  []domain.ImageLayer
	imageDetailScroll  int
	imageDetailErr     string

	networkItems        []domain.Network
	networkCursor       int
	networkSelected     map[string]bool
	networkLoading      bool
	networkConfirming   bool
	networkRemoving     bool
	networkCreating     bool
	networkNameDraft    string
	networkSubnetDraft  string
	networkGatewayDraft string
	networkCreateField  int
	networkError        string
	networkResult       string

	volumeItems      []domain.Volume
	volumeCursor     int
	volumeSelected   map[string]bool
	volumeLoading    bool
	volumeConfirming bool
	volumeRemoving   bool
	volumeCreating   bool
	volumeNameDraft  string
	volumeError      string
	volumeResult     string

	composeCuratorTab     composeCuratorTab
	composeCuratorMode    composeCuratorMode
	composeRunning        []composeStackEntry
	composeCatalogEntries []catalog.Entry
	composeCuratorCursor  int
	composeCuratorFilter  string
	composeCuratorMessage string
	composeCuratorErr     string
	composeCuratorEdit    string
	// composeGit* back the Git clone/import flow (composeCuratorGit and
	// composeCuratorGitPick) — the cloned repo's temp dir and its Compose files.
	composeGitDir             string
	composeGitFiles           []string
	composeGitCursor          int
	composeGitURL             string
	composeGitUpdate          gitUpdate
	composeCuratorEditCursor  int
	composeCuratorEditor      editorArea
	composeCuratorEditEntryID string
	composeCuratorEditFile    string
	composeCuratorStatus      composeStatusFilter
	composeBrowseDir          string
	composeBrowseFiles        []createFileEntry
	composeBrowseCursor       int
	composeBrowseErr          string
	composeBrowseLoading      bool
	composeDeployConflicts    []string
	composeDeployPendingEntry catalog.Entry
	composeDeployPendingPath  string
	composeDeployPath         string

	// eventsReconnecting mirrors the event-stream backoff loop so statusLeft
	// can show it's happening instead of going silent for up to 30s.
	eventsReconnecting bool

	// appVersion is this build's version (set via WithVersion — a "dev"
	// build never has anything to compare against, see update.IsNewer).
	// updateIgnoredVersion/updateLastCheck mirror config.Settings'
	// UpdateIgnoredVersion/UpdateLastCheck (see persistedSettings) rather
	// than living in appSettings/settingsDraft: they're app state that
	// happens to persist, not a user-editable preference with a settings
	// row of its own the way GraphStyle etc. are. updateAvailableVersion
	// is non-empty while the "update available" overlay (or its result) is
	// live; restartExecPath is set once an install finishes — see
	// RestartExecPath in update.go for why main(), not this package, acts
	// on it.
	appVersion             string
	updateIgnoredVersion   string
	updateLastCheck        time.Time
	updateChecking         bool
	updateAvailableVersion string
	updateCheckErr         error
	updateInstalling       bool
	restartExecPath        string

	// updateInstallProgress drives the update overlay's fake install
	// progress bar (see tickUpdateProgress) — cosmetic, on a fixed clock,
	// independent of how long the real installUpdateCmd actually takes.
	// updateInstallReady/Err/ExePath hold that real command's result once
	// it arrives; finalizeUpdateInstall only acts on it once the bar has
	// also finished animating (see the updateInstalledMsg/
	// updateProgressTickMsg handlers), so a fast network doesn't make the
	// bar-fill look instant and pointless. A failure is the one exception:
	// it finalizes immediately rather than making the user watch a bar
	// fill toward what turns out to be bad news.
	updateInstallProgress int
	updateInstallReady    bool
	updateInstallErr      error
	updateInstallExePath  string
	// updateInstallSucceeded is set once a successful install has
	// finalized — the overlay swaps to a "updated to vX — press enter to
	// restart" message and waits there. A quit-on-timer used to do this
	// automatically, but any fixed delay is either too short to actually
	// read (the original "over in a flash" report) or an arbitrary wait
	// for someone who read it in half the time — enter puts the user in
	// control of exactly when the restart happens instead.
	updateInstallSucceeded bool

	// aiAnalyzing/aiAnalysis/aiAnalysisErr mirror the update-check pattern
	// above (updateChecking/updateCheckErr) for the Problems pane's "a"
	// (analyze with AI) action. aiAnalysisFor is the problem row's ID the
	// current result/error/in-flight request actually belongs to — checked
	// against whatever row is currently selected before ever rendering
	// aiAnalysis/aiAnalysisErr, so moving the cursor to a different problem
	// while a request is in flight (or after one finished) never shows a
	// stale result attributed to the wrong container.
	aiAnalyzing   bool
	aiAnalysis    string
	aiAnalysisErr error
	aiAnalysisFor domain.ResourceID
}

// aboutSpotlight is one moving light in the About screen's animation
// (a port of terminaltexteffects' "spotlights" effect): it wanders to
// random points within the logo grid during the search phase, illuminating
// whatever glyphs it passes near, then converges on the grid's center once
// the search window ends so the reveal can expand outward from there.
type aboutSpotlight struct {
	row, col             float64 // current position, in grid coordinates
	targetRow, targetCol float64
	speed                float64 // grid cells covered per frame
}

const (
	aboutSpotlightCount = 3
	// aboutSearchFrames, aboutConvergeFrames, and aboutExpandFrames are the
	// three phases in sequence: wander randomly, snap targets to center and
	// converge, then grow a reveal radius from center until every glyph is
	// lit. Once frame passes the sum of all three the render is a stable,
	// fully-lit final state — no separate "done" flag needed.
	aboutSearchFrames   = 70
	aboutConvergeFrames = 20
	aboutExpandFrames   = 18
	// aboutBeamRadius and aboutBeamFalloff shape each spotlight's beam: a
	// hard-lit core out to radius*(1-falloff), then a soft linear fade to
	// unlit at the full radius, rather than a hard-edged circle.
	aboutBeamRadius  = 2.4
	aboutBeamFalloff = 0.6
)

// newAboutSpotlights spawns count spotlights at random positions within a
// rows x cols grid, each already wandering toward its own random target.
func newAboutSpotlights(count, rows, cols int) []aboutSpotlight {
	spotlights := make([]aboutSpotlight, count)
	for i := range spotlights {
		row, col := randomAboutTarget(rows, cols)
		targetRow, targetCol := randomAboutTarget(rows, cols)
		spotlights[i] = aboutSpotlight{
			row: row, col: col,
			targetRow: targetRow, targetCol: targetCol,
			speed: 0.35 + rand.Float64()*0.4,
		}
	}
	return spotlights
}

func randomAboutTarget(rows, cols int) (float64, float64) {
	if rows <= 1 {
		rows = 2
	}
	if cols <= 1 {
		cols = 2
	}
	return rand.Float64() * float64(rows-1), rand.Float64() * float64(cols-1)
}

// tickAboutSpotlights advances the About screen's animation one frame.
// During the search window each spotlight wanders toward its own random
// target, picking a new one on arrival; once the window ends, every
// spotlight's target snaps to the grid center so they visibly converge —
// matching the reference effect's "search, then converge" behavior. The
// expand phase that follows needs no per-spotlight state; it's computed
// purely from frame count in spotlightRowCells.
func (m Model) tickAboutSpotlights() Model {
	rows := len(aboutLogo())
	cols := aboutContentWidth(m.width)
	if cols <= 0 {
		return m
	}
	converging := m.aboutFrame >= aboutSearchFrames
	centerRow, centerCol := float64(rows-1)/2, float64(cols-1)/2

	for i := range m.aboutSpotlights {
		sp := &m.aboutSpotlights[i]
		if converging {
			sp.targetRow, sp.targetCol = centerRow, centerCol
		}
		dRow, dCol := sp.targetRow-sp.row, sp.targetCol-sp.col
		dist := math.Hypot(dRow, dCol)
		if dist <= sp.speed {
			sp.row, sp.col = sp.targetRow, sp.targetCol
			if !converging {
				sp.targetRow, sp.targetCol = randomAboutTarget(rows, cols)
			}
			continue
		}
		sp.row += dRow / dist * sp.speed
		sp.col += dCol / dist * sp.speed
	}
	return m
}

var clipboardWriter io.Writer = os.Stderr
var openTarget = defaultOpenTarget
var applyComposeCreate = defaultApplyComposeCreate
var applyComposeAdopt = defaultApplyComposeAdopt
var applyComposeStack = defaultApplyComposeStack
var applyComposeDelete = defaultApplyComposeDelete
var applyComposeDeleteStack = defaultApplyComposeDeleteStack
var applyComposeReplicate = defaultApplyComposeReplicate
var composeCommand = runDockerCompose

type snapshotMsg struct {
	epoch    uint64
	snapshot domain.Snapshot
	err      error
}

type detailMsg struct {
	epoch     uint64
	id        domain.ResourceID
	container domain.Container
	err       error
}

type statsMsg struct {
	epoch uint64
	stats domain.ContainerStats
	err   error
}

type statsTickMsg struct {
	id domain.ResourceID
}

// dashboardStatsMsg/dashboardTickMsg drive the Dashboard overlay's own
// stats-polling loop — deliberately separate from statsMsg/statsTickMsg's
// single-selected-container loop above (see dashboardRefreshCmd) rather
// than reusing it, so there's no risk of the two interacting and
// regressing the already-fixed "stats loading flash" bug that loop's
// gating logic depends on.
type dashboardStatsMsg struct {
	stats domain.ContainerStats
	err   error // one container's fetch failing shouldn't blank the rest

	// hasMeta/restarts carry the container's restart count when this poll
	// also inspected it (the inspect is only repeated every
	// dashboardMetaTTL, not on every stats tick).
	hasMeta  bool
	restarts int
}

type dashboardTickMsg struct{}

type statsHistory struct {
	CPU        []float64
	Memory     []uint64
	NetworkRx  []uint64
	NetworkTx  []uint64
	BlockTotal []uint64
	PIDs       []uint64
	maxCPU     float64
	maxMemory  uint64
	maxNetwork uint64
	maxBlock   uint64
	maxPIDs    uint64
	lastStats  *domain.ContainerStats
}

type actionDoneMsg struct {
	label string
	err   error
	// skipRefresh opts out of the case's usual post-success m.refreshCmd()
	// — for an action where refreshing immediately is actively wrong (a
	// successful host shutdown/reboot, where the very next refresh attempt
	// is expected to fail once the host actually goes down, stomping the
	// success status with a misleading "Docker is unavailable"). Defaults
	// false so every existing actionCmd caller (Restart, StartStop) is
	// unaffected.
	skipRefresh bool
}

// stackLogsStartedMsg is logsStartedMsg for a merged Compose-stack stream.
type stackLogsStartedMsg struct {
	epoch   uint64
	project string
	lines   <-chan string
	cancel  context.CancelFunc
	done    <-chan struct{}
	err     error
}

type logsStartedMsg struct {
	epoch  uint64
	id     domain.ResourceID
	lines  <-chan string
	cancel context.CancelFunc
	// done is closed by cancel; the forward/read goroutines select on it so
	// abandoning a stream (container switch) unblocks them even when the
	// destination channel is full, instead of leaking the goroutine and the
	// open Docker log reader.
	done <-chan struct{}
	err  error
}

type eventsStartedMsg struct {
	epoch  uint64
	events <-chan domain.ContainerEvent
	cancel context.CancelFunc
	err    error
}

type containerEventMsg struct {
	epoch uint64
	event domain.ContainerEvent
}

type eventStreamClosedMsg struct{ epoch uint64 }

type eventsReconnectTickMsg struct{ epoch uint64 }

type eventRefreshTickMsg struct{ epoch uint64 }

type logTickMsg struct{}

type aboutTickMsg struct{}

type statusPulseTickMsg struct{}

type omarchyThemeTickMsg struct{}

type openDoneMsg struct {
	label string
	err   error
}

type systemSwitchMsg struct {
	system   config.System
	provider app.Provider
	err      error
}

type systemTunnelMsg struct {
	system config.System
	test   bool
	err    error
}

// execShellDoneMsg carries the result of an exec-shell session back into
// Update once the terminal handoff (tea.ExecProcess) returns control to the
// TUI.
type execShellDoneMsg struct {
	name string
	err  error
}

type systemTestMsg struct {
	system config.System
	err    error
}

type createDoneMsg struct {
	name   string
	id     domain.ResourceID
	edited bool
	// pasted marks this as a Paste's apply result (see pasteApplyCmd,
	// paste.go) — same message shape as a plain create/edit, just its own
	// status wording ("pasted X" instead of "created X").
	pasted bool
	err    error
	// project/service are set by the Compose create/adopt paths, which
	// have no container ID to report here (see pendingSelectProject) —
	// empty for a standalone create/edit, which reports id instead.
	project string
	service string
}

type imageListMsg struct {
	images []domain.Image
	err    error
}

type imageRemoveDoneMsg struct {
	removed  []string
	failures []string
}

type networkListMsg struct {
	networks []domain.Network
	err      error
}

type networkRemoveDoneMsg struct {
	removed  []string
	failures []string
}

type volumeListMsg struct {
	volumes []domain.Volume
	err     error
}

type volumeRemoveDoneMsg struct {
	removed  []string
	failures []string
}

type networkCreateDoneMsg struct {
	name string
	err  error
}

type volumeCreateDoneMsg struct {
	name string
	err  error
}

type imageTagsMsg struct {
	ref  string
	tags []string
	err  error
}

type imagePullDoneMsg struct {
	ref string
	err error
}

type imageHistoryMsg struct {
	ref    string
	layers []domain.ImageLayer
	err    error
}

func NewModel(provider app.Provider) Model {
	return NewModelWithSettings(provider, config.Settings{}, "")
}

func NewModelWithSettings(provider app.Provider, persisted config.Settings, settingsPath string) Model {
	return NewModelWithProviderFactory(provider, persisted, settingsPath, nil)
}

func NewModelWithProviderFactory(provider app.Provider, persisted config.Settings, settingsPath string, factory providerFactory) Model {
	theme := whatthedockTheme()
	themes := pickableThemes()
	initialThemeName := theme.Name
	if persisted.Theme != "" {
		initialThemeName = persisted.Theme
	}
	if isMatchOmarchy(initialThemeName) {
		initialThemeName = omarchyThemeName
	}
	themePicker := tideui.NewThemePicker(tideui.ThemePickerOptions{Themes: themes, InitialTheme: initialThemeName, Title: "THEMES"})
	theme = themePicker.ConfirmedTheme()
	settings := defaultSettings()
	settings.applyPersisted(persisted)
	setEditorVimMode(settings.CreateVim)
	persisted = config.NormalizeSystems(persisted)
	var updateLastCheck time.Time
	if persisted.UpdateLastCheck != "" {
		updateLastCheck, _ = time.Parse(time.RFC3339, persisted.UpdateLastCheck)
	}
	m := Model{
		provider:             provider,
		theme:                theme,
		themes:               themePicker,
		mode:                 settings.DefaultActivity,
		settings:             settings,
		settingsDraft:        settings,
		settingsPath:         settingsPath,
		catalogDir:           catalog.DirForSettings(settingsPath),
		systems:              persisted.Systems,
		activeSystem:         persisted.ActiveSystem,
		providerFor:          factory,
		statsHistory:         map[domain.ResourceID]statsHistory{},
		logViews:             map[domain.ResourceID]logViewState{},
		logFollow:            true,
		collapsed:            map[string]bool{},
		loading:              true,
		status:               statusConnecting,
		appVersion:           "dev",
		updateIgnoredVersion: persisted.UpdateIgnoredVersion,
		updateLastCheck:      updateLastCheck,
		storePassword:        systems.StorePassword,
		forgetPassword:       systems.ForgetPassword,
		passwordFor:          systems.PasswordFor,
		registryLogin:        systems.RegistryLoginFor,
		storeRegistryLogin:   systems.StoreRegistryLogin,
		forgetRegistryLogin:  systems.ForgetRegistryLogin,
		clipboard:            clipboard.NewDeploymentClipboard(),
	}
	if host := provider.Host(); host.ID != "demo" {
		if system := config.FindSystem(m.systems, string(host.ID)); system != nil {
			m.activeSystem, m.connectedSystem = system.ID, *system
		} else {
			m.connectedSystem = config.System{ID: string(host.ID), Name: host.Name, Kind: "local"}
			m.activeSystem = m.connectedSystem.ID
		}
	}
	if isMatchOmarchy(theme.Name) {
		m.omarchyWatching = true
	}
	if settings.StartInDashboard {
		m.overlay = overlayDashboard
	}
	return m
}

// WithVersion sets the running build's version (from cmd/whatthedock's
// ldflags-injected main.version) — a separate step from construction so
// every other caller (tests, the demo path) doesn't have to thread a
// version string through just to get "dev", the correct default for a
// non-release build (see update.IsNewer).
func (m Model) WithVersion(version string) Model {
	m.appVersion = version
	return m
}

// WithStatus overrides the initial "connecting to Docker" status set in
// NewModelWithProviderFactory — for main() to explain a startup fallback
// (e.g. the configured active system couldn't connect, so this launched
// against local Docker instead) before the first frame ever paints.
func (m Model) WithStatus(status string, isErr bool) Model {
	m.status, m.statusErr = status, isErr
	return m
}

func defaultSettings() appSettings {
	return appSettings{
		GraphStyle:      graphStyleWave,
		GraphColor:      graphColorGradient,
		LogColor:        logColorFull,
		LogHealthColor:  true,
		ShowDeltas:      true,
		ModalShadow:     true,
		StatsRefresh:    2 * time.Second,
		DefaultActivity: activityProblems,
	}
}

func (s *appSettings) applyPersisted(persisted config.Settings) {
	switch persisted.GraphStyle {
	case "blocks":
		s.GraphStyle = graphStyleBlocks
	case "braille":
		s.GraphStyle = graphStyleBraille
	case "bars":
		s.GraphStyle = graphStyleBars
	case "gauge":
		s.GraphStyle = graphStyleGauge
	case "wave", "":
		s.GraphStyle = graphStyleWave
	}
	switch persisted.GraphColor {
	case "metric":
		s.GraphColor = graphColorMetric
	case "mono":
		s.GraphColor = graphColorMono
	case "gradient", "":
		s.GraphColor = graphColorGradient
	}
	switch persisted.LogColor {
	case "severity":
		s.LogColor = logColorSeverity
	case "http":
		s.LogColor = logColorHTTP
	case "mono":
		s.LogColor = logColorMono
	case "full", "":
		s.LogColor = logColorFull
	}
	if persisted.LogHealthColor != nil {
		s.LogHealthColor = *persisted.LogHealthColor
	}
	if persisted.ShowDeltas != nil {
		s.ShowDeltas = *persisted.ShowDeltas
	}
	if persisted.CreateVim != nil {
		s.CreateVim = *persisted.CreateVim
	}
	if persisted.ModalShadow != nil {
		s.ModalShadow = *persisted.ModalShadow
	}
	if persisted.StatsRefresh != "" {
		if interval, err := time.ParseDuration(persisted.StatsRefresh); err == nil && interval > 0 {
			s.StatsRefresh = interval
		}
	}
	switch persisted.DefaultActivity {
	case "logs":
		s.DefaultActivity = activityLogs
	case "stats":
		s.DefaultActivity = activityStats
	case "problems", "":
		s.DefaultActivity = activityProblems
	}
	if persisted.StartInDashboard != nil {
		s.StartInDashboard = *persisted.StartInDashboard
	}
	switch persisted.AppLog {
	case "on":
		s.AppLog = appLogOn
	case "save":
		s.AppLog = appLogSave
	case "off", "":
		s.AppLog = appLogOff
	}
	switch persisted.AIProvider {
	case "openai":
		s.AIProvider = aiProviderOpenAI
	case "gemini":
		s.AIProvider = aiProviderGemini
	case "custom":
		s.AIProvider = aiProviderCustom
	case "anthropic", "":
		s.AIProvider = aiProviderAnthropic
	}
	s.AIModel = persisted.AIModel
	s.AIAPIKey = persisted.AIAPIKey
	s.AIBaseURL = persisted.AIBaseURL
}

func (s appSettings) persisted() config.Settings {
	showDeltas := s.ShowDeltas
	logHealthColor := s.LogHealthColor
	createVim := s.CreateVim
	modalShadow := s.ModalShadow
	startInDashboard := s.StartInDashboard
	return config.Settings{
		GraphStyle:       s.GraphStyle.String(),
		GraphColor:       s.GraphColor.String(),
		LogColor:         s.LogColor.String(),
		LogHealthColor:   &logHealthColor,
		ShowDeltas:       &showDeltas,
		CreateVim:        &createVim,
		ModalShadow:      &modalShadow,
		StatsRefresh:     formatRefreshInterval(s.StatsRefresh),
		DefaultActivity:  activityModeName(s.DefaultActivity),
		StartInDashboard: &startInDashboard,
		AppLog:           s.AppLog.String(),
		AIProvider:       s.AIProvider.String(),
		AIModel:          s.AIModel,
		AIAPIKey:         s.AIAPIKey,
		AIBaseURL:        s.AIBaseURL,
	}
}

func (m Model) persistedSettings() config.Settings {
	settings := m.settings.persisted()
	settings.Theme = m.theme.Name
	settings.Systems = append([]config.System(nil), m.systems...)
	settings.ActiveSystem = m.activeSystem
	settings.UpdateIgnoredVersion = m.updateIgnoredVersion
	if !m.updateLastCheck.IsZero() {
		settings.UpdateLastCheck = m.updateLastCheck.Format(time.RFC3339)
	}
	return config.NormalizeSystems(settings)
}

func whatthedockTheme() tideui.Theme {
	return tideui.Theme{
		Name:          "whatthedock",
		Bg:            "#101419",
		Fg:            "#e8edf2",
		Border:        "#333c46",
		BorderFocus:   "#7dcfff",
		Selected:      "#26313a",
		Unread:        "#80c990",
		Dimmed:        "#9aa6b2",
		StatusBar:     "#1e242b",
		StatusFg:      "#e8edf2",
		Error:         "#e06c75",
		Overlay:       "#171c22",
		OverlayBorder: "#7dcfff",
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.refreshCmd(), m.startEventsCmd(), tickStatusPulse()}
	if m.omarchyWatching {
		cmds = append(cmds, tickOmarchyTheme())
	}
	if cmd := m.autoCheckForUpdateCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// Settings > Start in dashboard opens the Dashboard overlay from the
	// very first frame (see NewModelWithProviderFactory), but that alone
	// doesn't start its stats-polling loop — dashboardRefreshCmd is the
	// same command the 'd' key dispatches, and it's already a no-op
	// (returns nil) unless m.overlay == overlayDashboard, so this is safe
	// to call unconditionally.
	if cmd := m.dashboardRefreshCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// Update is bubbletea's entry point — a thin wrapper around updateStep that
// also records the status-bar transition into the app log (see appLogMode),
// so every one of updateStep's ~70 existing m.status/m.statusErr call sites
// gets logged for free instead of needing to be touched individually.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	prevStatus, prevErr := m.status, m.statusErr
	next, cmd := m.updateStep(msg)
	if nm, ok := next.(Model); ok {
		nm.recordAppLog(prevStatus, prevErr)
		return nm, cmd
	}
	return next, cmd
}

func (m Model) updateStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case snapshotMsg:
		if msg.epoch != m.systemEpoch {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.status, m.statusErr = friendlyDockerError(msg.err), true
			m.snapshot = domain.Snapshot{Host: m.provider.Host(), Refreshed: time.Now()}
			m.rows = m.buildRows()
			m.focusedTreeKey = treeRowKey{}
			m.clearSelectedContainer()
			return m, nil
		}
		// A routine refresh (the 250ms-debounced re-snapshot after any
		// Docker event — see eventRefreshTickCmd) fires after almost every
		// action, including the action that just set a status (success or
		// error) the user hasn't had a chance to read yet — e.g. Start/Stop
		// and Restart's "…complete" message, which used to be stomped back
		// to "Docker connected" within a fraction of a second. Hold any
		// explicit status on screen for at least statusHoldMinDuration —
		// long enough to actually read — instead of letting the very next
		// routine refresh stomp it; an explicit action still overwrites
		// m.status directly regardless of the hold, so a genuinely new event
		// (retrying, a different action) always takes over immediately. Once
		// the hold has passed, routine refreshes resume clearing it on their
		// own — a status that's simply gone stale doesn't stay pinned
		// forever with no explicit action to clear it.
		if m.status != "Docker connected" && m.status != m.lastStatusText {
			m.lastStatusText = m.status
			m.statusSince = time.Now()
		}
		if m.status == "Docker connected" || m.status == statusConnecting || time.Since(m.statusSince) >= statusHoldMinDuration {
			m.status, m.statusErr = "Docker connected", false
		}
		if !m.focusedTreeKey.valid {
			m.syncFocusedTreeKey()
		}
		previousCursor := m.cursor
		m.snapshot = msg.snapshot
		m.rows = m.buildRows()
		if m.pendingSelectProject != "" || m.pendingSelectService != "" {
			// A stack create/edit has no single service to land on (see
			// stackComposeCmd) — pendingSelectService stays empty in that
			// case, so land on the project row itself instead.
			var key treeRowKey
			var ok bool
			if m.pendingSelectService == "" {
				key, ok = m.findProjectRowKey(m.pendingSelectProject)
			} else {
				key, ok = m.findContainerRowKey(m.pendingSelectProject, m.pendingSelectService)
			}
			if ok {
				m.focusedTreeKey = key
				delete(m.collapsed, m.pendingSelectProject) // don't leave the new service hidden under a collapsed project
			}
			// One-shot regardless of whether it resolved — see the field's
			// doc comment; a miss here (compose up hasn't reflected in the
			// very next snapshot yet) just falls back to the tree staying
			// where it was, same as any other refresh.
			m.pendingSelectProject, m.pendingSelectService = "", ""
		}
		return m, m.restoreFocusedTreeRow(previousCursor, true)
	case standaloneEditMsg:
		selected := m.selectedContainer()
		if msg.epoch != m.systemEpoch || m.overlay != overlayNone || selected == nil || selected.ID != msg.id {
			return m, nil
		}
		if msg.err != nil {
			m.status, m.statusErr = "edit: "+friendlyDockerError(msg.err), true
			return m, nil
		}
		if msg.container.ID != msg.id {
			m.status, m.statusErr = "edit: container is no longer available", true
			return m, nil
		}
		m.openStandaloneEdit(msg.container)
		return m, nil
	case detailMsg:
		if msg.epoch != m.systemEpoch || msg.id != m.selectedID {
			// A newer selection has since superseded this in-flight request; discard it.
			return m, nil
		}
		if msg.err != nil {
			m.status, m.statusErr = friendlyDockerError(msg.err), true
			return m, nil
		}
		m.saveLogViewState()
		selectionChanged := m.selected == nil || msg.container.ID != m.selected.ID || m.stackLogs != ""
		m.stackLogs = ""
		m.selected = &msg.container
		if selectionChanged {
			if m.logCancel != nil {
				m.logCancel()
				m.logCancel = nil
			}
			m.logChan = nil
			m.logLines = nil
			m.logErr = nil
			m.logReplaceOnDrain = false
			m.inspectorScroll = 0
			m.inspectorCursor = 0
		}
		m.restoreLogViewState(msg.container.ID)
		if m.mode == activityStats {
			m.statsLoading = true
			m.statsErr = nil
			return m, m.loadStatsCmd(msg.container.ID)
		}
		if !selectionChanged && m.logChan != nil {
			return m, nil
		}
		return m, m.startLogsCmd(msg.container.ID)
	case logsStartedMsg:
		if msg.epoch != m.systemEpoch || msg.id != m.selectedID {
			if msg.cancel != nil {
				msg.cancel()
			}
			return m, nil
		}
		if m.logCancel != nil {
			m.logCancel()
		}
		if len(m.logLines) == 0 {
			m.logLines = nil
			m.logReplaceOnDrain = false
		} else {
			m.logReplaceOnDrain = true
		}
		m.logErr = msg.err
		m.logLoading = false
		if msg.err != nil {
			m.logReplaceOnDrain = false
			m.status, m.statusErr = friendlyDockerError(msg.err), true
			return m, nil
		}
		m.logChan = make(chan string, 256)
		m.logCancel = msg.cancel
		go forwardLogs(msg.lines, m.logChan, msg.done)
		return m, tickLogs()
	case stackLogsStartedMsg:
		if msg.epoch != m.systemEpoch || msg.project != m.stackLogs {
			if msg.cancel != nil {
				msg.cancel()
			}
			return m, nil
		}
		if m.logCancel != nil {
			m.logCancel()
		}
		m.logErr = msg.err
		m.logLoading = false
		if msg.err != nil {
			m.status, m.statusErr = friendlyDockerError(msg.err), true
			return m, nil
		}
		m.logLines = nil
		m.logReplaceOnDrain = false
		m.logChan = make(chan string, 256)
		m.logCancel = msg.cancel
		go forwardLogs(msg.lines, m.logChan, msg.done)
		return m, tickLogs()
	case eventsStartedMsg:
		if msg.epoch != m.systemEpoch {
			if msg.cancel != nil {
				msg.cancel()
			}
			return m, nil
		}
		if msg.err != nil {
			m.eventsReconnecting = true
			m.advanceEventBackoff()
			return m, m.eventsReconnectCmd()
		}
		m.eventsReconnecting = false
		m.eventChan = msg.events
		m.eventCancel = msg.cancel
		m.eventBackoff = 0
		return m, waitForContainerEvent(m.eventChan, m.systemEpoch)
	case containerEventMsg:
		if msg.epoch != m.systemEpoch {
			return m, nil
		}
		m.recordActivity(msg.event)
		alreadyDirty := m.snapshotDirty
		m.snapshotDirty = true
		if alreadyDirty {
			return m, waitForContainerEvent(m.eventChan, m.systemEpoch)
		}
		return m, tea.Batch(waitForContainerEvent(m.eventChan, m.systemEpoch), m.eventRefreshTickCmd())
	case eventStreamClosedMsg:
		if msg.epoch != m.systemEpoch {
			return m, nil
		}
		m.eventChan = nil
		if m.eventCancel != nil {
			m.eventCancel()
			m.eventCancel = nil
		}
		m.eventsReconnecting = true
		m.advanceEventBackoff()
		return m, m.eventsReconnectCmd()
	case eventsReconnectTickMsg:
		if msg.epoch != m.systemEpoch {
			return m, nil
		}
		return m, m.startEventsCmd()
	case eventRefreshTickMsg:
		if msg.epoch != m.systemEpoch || !m.snapshotDirty {
			return m, nil
		}
		m.snapshotDirty = false
		return m, m.refreshCmd()
	case logTickMsg:
		m.drainLogs()
		if m.logChan == nil {
			return m, nil
		}
		return m, tickLogs()
	case aboutTickMsg:
		if m.overlay != overlayAbout {
			return m, nil
		}
		m.aboutFrame++
		m = m.tickAboutSpotlights()
		return m, tickAbout()
	case statusPulseTickMsg:
		m.statusPulseFrame++
		m.drainActionProgress()
		m.tickHostPowerActionProgress()
		if done, ready := m.tickCreateActionProgress(); ready {
			return m.finishCreateDone(done)
		}
		return m, tickStatusPulse()
	case omarchyThemeTickMsg:
		if m.themes.Opened() {
			return m, tickOmarchyTheme()
		}
		if !isMatchOmarchy(m.theme.Name) {
			m.omarchyWatching = false
			return m, nil
		}
		m.omarchyWatching = true
		sig := omarchySignature()
		if sig == "" || sig != m.omarchySig {
			if theme, ok := loadOmarchyTheme(); ok {
				m.omarchySig = sig
				m.theme = theme
				m.themes = tideui.NewThemePicker(tideui.ThemePickerOptions{Themes: pickableThemes(), InitialTheme: omarchyThemeName, Title: "THEMES"})
				return m, tea.Batch(tickOmarchyTheme(), setTermColorsCmd(theme))
			}
		}
		return m, tickOmarchyTheme()
	case statsMsg:
		if msg.epoch != m.systemEpoch || msg.stats.ID != m.selectedID {
			return m, nil
		}
		m.statsLoading = false
		m.statsErr = msg.err
		if msg.err != nil {
			return m, m.nextStatsTickCmd(msg.stats.ID)
		}
		m.stats = &msg.stats
		m.statsID = msg.stats.ID
		m.appendStats(msg.stats)
		return m, m.nextStatsTickCmd(msg.stats.ID)
	case statsTickMsg:
		if m.mode != activityStats || msg.id != m.selectedID || m.statsLoading {
			return m, nil
		}
		// Deliberately does NOT re-arm statsLoading here: it should only be
		// true for the genuine first load of a newly selected container
		// (set directly wherever selection changes — see detailMsg,
		// actions.ShowStats, and "g"), never on a routine background poll.
		// A stats fetch that keeps failing leaves m.stats nil forever, so
		// re-arming it on every tick here used to flip the "loading
		// stats…" header on and off once per poll interval indefinitely —
		// reported live as text flashing too fast to read.
		return m, m.loadStatsCmd(msg.id)
	case dashboardStatsMsg:
		// A response for a screen the user already left (closed the
		// overlay since this was dispatched) — discard rather than
		// appending into history nobody's looking at anymore.
		if m.overlay != overlayDashboard {
			return m, nil
		}
		if msg.hasMeta {
			if m.dashboardMeta == nil {
				m.dashboardMeta = map[domain.ResourceID]dashboardMeta{}
			}
			m.dashboardMeta[msg.stats.ID] = dashboardMeta{restarts: msg.restarts, fetched: time.Now()}
		}
		if msg.err == nil {
			m.appendStats(msg.stats)
		}
		return m, nil
	case dashboardTickMsg:
		if m.overlay != overlayDashboard {
			return m, nil
		}
		// Snapshot the fleet aggregate once per interval (the responses
		// from the previous fan-out have landed by now) and restart the
		// mood strip's post-refresh brightness pulse.
		m.appendFleetHistory()
		m.dashboardRefreshFrame = m.statusPulseFrame
		return m, m.dashboardRefreshCmd()
	case actionDoneMsg:
		m.busy = false
		m.actionProgress = nil
		m.actionProgressText = ""
		m.actionProgressPercent = 0
		if m.overlay == overlayHostPowerProgress {
			m.overlay = overlayNone
		}
		if msg.err != nil {
			m.status, m.statusErr = msg.label+": "+friendlyDockerError(msg.err), true
		} else {
			m.status, m.statusErr = msg.label+" complete", false
		}
		if msg.skipRefresh {
			return m, nil
		}
		return m, m.refreshCmd()
	case composeRestoreDoneMsg:
		m.busy = false
		m.actionProgress = nil
		m.actionProgressText = ""
		m.actionProgressPercent = 0
		if msg.err != nil {
			m.status, m.statusErr = "restore backup: "+friendlyDockerError(msg.err), true
			return m, nil
		}
		m.status, m.statusErr = "restored "+filepath.Base(msg.base)+" from "+filepath.Base(msg.backup)+" — run Replicate (u) to apply", false
		return m, nil
	case hostPowerNeedsPasswordMsg:
		m.busy = false
		m.actionProgress = nil
		m.actionProgressText = ""
		m.actionProgressPercent = 0
		m.hostPowerKind = msg.kind
		m.hostPowerPasswordError = msg.err.Error()
		m.hostPowerPassword = clearPasswordBuffer(m.hostPowerPassword)
		m.overlay = overlayHostPowerPassword
		return m, nil
	case updateCheckMsg:
		m.updateChecking = false
		m.updateLastCheck = time.Now()
		m.saveSettingsQuietly()
		if msg.err != nil {
			m.updateCheckErr = msg.err
			if msg.manual {
				m.status, m.statusErr = "check for update: "+friendlyDockerError(msg.err), true
			}
			return m, nil
		}
		m.updateCheckErr = nil
		if !update.IsNewer(m.appVersion, msg.latest) {
			if msg.manual {
				m.status, m.statusErr = "whatthedock "+m.appVersion+" is up to date", false
			}
			return m, nil
		}
		// The automatic background check stays quiet about a version the
		// user already said to ignore; a manual "Check for update" always
		// shows it — you asked, so it answers, regardless of any earlier
		// dismissal.
		if !msg.manual && msg.latest == m.updateIgnoredVersion {
			return m, nil
		}
		m.updateAvailableVersion = msg.latest
		// overlayDashboard is included alongside overlayNone here because
		// Settings > Start in dashboard can already have it open by the
		// time this message arrives (it's set at construction, before
		// Init's autoCheckForUpdateCmd has had a chance to respond) — the
		// update prompt should still interrupt that opening state the same
		// way it would an empty screen, rather than silently downgrading
		// to a status-bar hint the user has to go looking for in Settings.
		// A manual check (msg.manual) always shows the popup too: the user
		// just explicitly asked "is there an update?" from Settings' own
		// "Check for update" row, so answering with a passive status-bar
		// hint pointing back at the Settings screen they're already
		// standing in is useless — they asked, they get the install/ignore
		// prompt. Every other case (Create, a delete confirmation...) still
		// defers to the status-bar hint, since that really is active work
		// the automatic background check shouldn't barge in on.
		if m.overlay == overlayNone || m.overlay == overlayDashboard || msg.manual {
			m.overlay = overlayUpdate
		} else {
			m.status, m.statusErr = "update "+msg.latest+" available (see Settings)", false
		}
		return m, nil
	case updateInstalledMsg:
		m.updateInstallReady = true
		m.updateInstallErr = msg.err
		m.updateInstallExePath = msg.exePath
		// A failure finalizes right away — no reason to make the user
		// watch the fake bar fill toward bad news. A success waits for
		// the bar to finish animating (see updateProgressTickMsg below)
		// unless it's already there.
		if msg.err != nil || m.updateInstallProgress >= 100 {
			return m.finalizeUpdateInstall()
		}
		return m, nil
	case updateProgressTickMsg:
		if !m.updateInstalling {
			return m, nil // stale tick from an install attempt that already finished
		}
		m.updateInstallProgress = min(100, m.updateInstallProgress+updateProgressStep)
		if m.updateInstallProgress < 100 {
			return m, tickUpdateProgress()
		}
		if m.updateInstallReady {
			return m.finalizeUpdateInstall()
		}
		return m, nil // bar's done animating, still waiting on the real result
	case aiAnalysisDoneMsg:
		if msg.id != m.aiAnalysisFor {
			// A response for a row the user has since moved past (a newer
			// "a" press advanced aiAnalysisFor) — discard rather than
			// showing it under whatever's selected now.
			return m, nil
		}
		m.aiAnalyzing = false
		if msg.err != nil {
			m.aiAnalysisErr = msg.err
			return m, nil
		}
		m.aiAnalysis = msg.result
		return m, nil
	case createDoneMsg:
		// The real operation is complete here. Do not hold the modal open
		// for the cosmetic progress bar: its pulse can be interrupted or
		// starved, leaving a successful edit stuck at "finishing … 0%".
		return m.finishCreateDone(msg)
	case imageListMsg:
		m.imageLoading = false
		m.imageError = ""
		if msg.err != nil {
			m.imageError = friendlyDockerError(msg.err)
			return m, nil
		}
		sortImages(msg.images)
		m.imageItems = msg.images
		m.imageCursor = clamp(m.imageCursor, 0, max(0, len(m.imageItems)-1))
		return m, nil
	case imageRemoveDoneMsg:
		m.imageRemoving = false
		m.imageConfirming = false
		removed := make(map[string]bool, len(msg.removed))
		for _, ref := range msg.removed {
			removed[ref] = true
		}
		remaining := m.imageItems[:0]
		for _, image := range m.imageItems {
			if !removed[image.ID.ID] {
				remaining = append(remaining, image)
			}
		}
		m.imageItems = remaining
		m.imageCursor = clamp(m.imageCursor, 0, max(0, len(m.imageItems)-1))
		m.imageSelected = map[string]bool{}
		if len(msg.failures) > 0 {
			m.imageResult = fmt.Sprintf("removed %d image(s); %d failed", len(msg.removed), len(msg.failures))
			m.imageError = strings.Join(msg.failures, "; ")
		} else {
			m.imageResult = fmt.Sprintf("removed %d image(s)", len(msg.removed))
			m.imageError = ""
		}
		return m, m.refreshCmd()
	case imageTagsMsg:
		if m.imagePullStage != imagePullTags || m.imagePullRef != msg.ref {
			return m, nil
		}
		if msg.err != nil {
			m.imagePullErr = friendlyDockerError(msg.err)
			m.imagePullStage = imagePullPrompt
			return m, nil
		}
		m.imagePullTags = msg.tags
		m.imagePullCursor = clamp(m.imagePullCursor, 0, max(0, len(m.imagePullTags)-1))
		return m, nil
	case imageHistoryMsg:
		if !m.imageDetailOpen || m.imageDetailRef != msg.ref {
			return m, nil
		}
		m.imageDetailLoading = false
		if msg.err != nil {
			m.imageDetailErr = friendlyDockerError(msg.err)
			return m, nil
		}
		m.imageDetailLayers = msg.layers
		m.imageDetailScroll = 0
		return m, nil
	case imagePullDoneMsg:
		m.imagePullStage = imagePullNone
		m.actionProgress = nil
		m.actionProgressText = ""
		m.actionProgressPercent = 0
		if msg.err != nil {
			m.imageError = "pull " + msg.ref + ": " + friendlyDockerError(msg.err)
			if low := strings.ToLower(msg.err.Error()); strings.Contains(low, "unauthorized") || strings.Contains(low, "denied") || strings.Contains(low, "authentication") {
				m.imageError += " — press p, type the image, then Ctrl+L to save a registry login"
			}
			m.imageResult = ""
			return m, nil
		}
		m.imageError = ""
		m.imageResult = "pulled " + msg.ref
		m.imagePullDraft = ""
		return m, m.loadImagesCmd()
	case networkListMsg:
		m.networkLoading = false
		m.networkError = ""
		if msg.err != nil {
			m.networkError = friendlyDockerError(msg.err)
			return m, nil
		}
		sortNetworks(msg.networks)
		m.networkItems = msg.networks
		m.networkCursor = clamp(m.networkCursor, 0, max(0, len(m.networkItems)-1))
		return m, nil
	case networkRemoveDoneMsg:
		m.networkRemoving = false
		m.networkConfirming = false
		removed := make(map[string]bool, len(msg.removed))
		for _, id := range msg.removed {
			removed[id] = true
		}
		remaining := m.networkItems[:0]
		for _, network := range m.networkItems {
			if !removed[network.ID] {
				remaining = append(remaining, network)
			}
		}
		m.networkItems = remaining
		m.networkCursor = clamp(m.networkCursor, 0, max(0, len(m.networkItems)-1))
		m.networkSelected = map[string]bool{}
		if len(msg.failures) > 0 {
			m.networkResult = fmt.Sprintf("removed %d network(s); %d failed", len(msg.removed), len(msg.failures))
			m.networkError = strings.Join(msg.failures, "; ")
		} else {
			m.networkResult = fmt.Sprintf("removed %d network(s)", len(msg.removed))
			m.networkError = ""
		}
		return m, m.refreshCmd()
	case volumeListMsg:
		m.volumeLoading = false
		m.volumeError = ""
		if msg.err != nil {
			m.volumeError = friendlyDockerError(msg.err)
			return m, nil
		}
		sortVolumes(msg.volumes)
		m.volumeItems = msg.volumes
		m.volumeCursor = clamp(m.volumeCursor, 0, max(0, len(m.volumeItems)-1))
		return m, nil
	case volumeRemoveDoneMsg:
		m.volumeRemoving = false
		m.volumeConfirming = false
		removed := make(map[string]bool, len(msg.removed))
		for _, name := range msg.removed {
			removed[name] = true
		}
		remaining := m.volumeItems[:0]
		for _, volume := range m.volumeItems {
			if !removed[volume.Name] {
				remaining = append(remaining, volume)
			}
		}
		m.volumeItems = remaining
		m.volumeCursor = clamp(m.volumeCursor, 0, max(0, len(m.volumeItems)-1))
		m.volumeSelected = map[string]bool{}
		if len(msg.failures) > 0 {
			m.volumeResult = fmt.Sprintf("removed %d volume(s); %d failed", len(msg.removed), len(msg.failures))
			m.volumeError = strings.Join(msg.failures, "; ")
		} else {
			m.volumeResult = fmt.Sprintf("removed %d volume(s)", len(msg.removed))
			m.volumeError = ""
		}
		return m, m.refreshCmd()
	case networkCreateDoneMsg:
		m.networkCreating = false
		if msg.err != nil {
			m.networkError = friendlyDockerError(msg.err)
			m.networkResult = ""
			return m, nil
		}
		m.networkNameDraft, m.networkSubnetDraft, m.networkGatewayDraft = "", "", ""
		m.networkError = ""
		m.networkResult = "created network " + msg.name
		return m, m.loadNetworksCmd()
	case volumeCreateDoneMsg:
		m.volumeCreating = false
		if msg.err != nil {
			m.volumeError = friendlyDockerError(msg.err)
			m.volumeResult = ""
			return m, nil
		}
		m.volumeNameDraft = ""
		m.volumeError = ""
		m.volumeResult = "created volume " + msg.name
		return m, m.loadVolumesCmd()
	case composeLibraryOpenMsg:
		return m.handleComposeLibraryOpenMsg(msg)
	case composeCatalogImportMsg:
		return m.handleComposeCatalogImportMsg(msg)
	case composeCatalogBrowseMsg:
		return m.handleComposeCatalogBrowseMsg(msg)
	case composeGitCloneMsg:
		return m.handleComposeGitCloneMsg(msg)
	case composeGitUpdateMsg:
		return m.handleComposeGitUpdateMsg(msg)
	case ripple.SubmitMsg:
		if m.overlay == overlayComposeCuration && m.composeCuratorMode == composeCuratorEditFile {
			m.saveComposeCatalogEditor()
			return m, nil
		}
		if m.createEditingCompose {
			m.saveCreateEditor()
		}
		return m, nil
	case ripple.CancelMsg:
		if m.overlay == overlayComposeCuration && m.composeCuratorMode == composeCuratorEditFile {
			m.cancelComposeCatalogEditor()
			return m, nil
		}
		if m.createEditingCompose {
			m.cancelCreateEditor()
		}
		return m, nil
	case yankDoneMsg:
		if msg.err != nil {
			m.status, m.statusErr = "yank: "+friendlyDockerError(msg.err), true
			return m, nil
		}
		m.clipboard = m.clipboard.Yank(msg.pc)
		m.status, m.statusErr = "yanked "+msg.pc.Name, false
		return m, nil
	case pastePlanMsg:
		if msg.err != nil {
			m.status, m.statusErr = "paste: "+friendlyDockerError(msg.err), true
			return m, nil
		}
		plan := msg.plan
		m.pastePlan = &plan
		m.overlay = overlayPaste
		return m, nil
	case bindRedirectDoneMsg:
		if msg.fromForm && (m.overlay != overlayCreate || !m.createDraft.Pasting || m.createDraft.Mounts != msg.formMounts) {
			m.status, m.statusErr = "mounts changed while redirecting — press t again to use the current draft", true
			return m, nil
		}
		if msg.err != nil {
			m.status, m.statusErr = "redirect: "+friendlyDockerError(msg.err), true
			if m.overlay == overlayCreate {
				m.setCreateNotice("redirect: "+friendlyDockerError(msg.err), true)
			}
			return m, nil
		}
		plan := msg.plan
		m.pastePlan = &plan
		// Redirected from the create form (a paste draft) rather than the
		// review screen: fold the placeholder paths back into the draft so
		// the Mounts field and the next confirm reflect them.
		if m.overlay == overlayCreate && m.createDraft.Pasting {
			planCopy := plan
			m.createDraft.PastePlan = &planCopy
			m.createDraft.Mounts = formatSpecMounts(plan.Spec.Mounts)
		}
		message := ""
		isErr := false
		switch {
		case msg.redirected > 0 && len(msg.failed) > 0:
			message = fmt.Sprintf("redirected %d bind mount(s), %d failed: %s",
				msg.redirected, len(msg.failed), strings.Join(msg.failed, "; "))
			isErr = true
		case msg.redirected > 0:
			message = fmt.Sprintf("redirected %d bind mount(s) to placeholder paths — originals saved as labels", msg.redirected)
		case len(msg.failed) > 0:
			message = "redirect failed: " + strings.Join(msg.failed, "; ")
			isErr = true
		default:
			message = "nothing to redirect — no missing bind-mount paths"
		}
		m.status, m.statusErr = message, isErr
		if m.overlay == overlayCreate && m.createDraft.Pasting {
			m.setCreateNotice(message, isErr)
		}
		return m, nil
	case createOverrideCheckMsg:
		if m.overlay == overlayCreate && m.createDraft.Mode == createModeCompose && m.createDraft.Service == msg.service && m.createDraft.ComposeFile == msg.base {
			m.createDraft.BaseFileMissing = msg.baseFileMissing
			if msg.found {
				m.createDraft.OverrideRaw = msg.content
				m.createDraft.OverrideRawSet = true
				m.createDraft.OverrideLoaded = true
				m.createDraft.OverrideRawBase = false
				// Same async-load-races-user-edits case as
				// createSelectedComposeFileMsg below, for the "an override
				// already exists" branch: skip repopulating when a field has
				// already diverged from the baseline.
				if !m.createDraft.composeContentChanged() {
					m.createDraft.loadFields(msg.content)
				}
				m.status, m.statusErr = "loaded existing override for "+msg.service, false
			} else if msg.baseFileMissing && m.createDraft.Editing {
				// Only the edit/adopt flow is about an existing container; a
				// fresh create draft must not inherit the selection's shape.
				m.backfillAdoptDraft(m.selectedContainer())
			}
		}
		return m, nil
	case composeLayersMsg:
		if msg.epoch != m.systemEpoch || m.overlay != overlayCreate || !m.createDraft.layersLoading || m.createDraft.ComposeFile != msg.base || m.createDraft.Service != msg.service {
			return m, nil
		}
		m.createDraft.layersLoading = false
		if msg.err != nil {
			m.createDraft.layersError = "loading Compose layers: " + friendlyDockerError(msg.err)
			m.setCreateNotice(m.createDraft.layersError, true)
			return m, nil
		}
		if err := m.loadLayeredComposeFields(msg); err != nil {
			m.createDraft.layersError = err.Error()
			m.setCreateNotice(m.createDraft.layersError, true)
		}
		return m, nil
	case createStackFileCheckMsg:
		if m.overlay != overlayCreate || m.createDraft.Project != msg.project {
			return m, nil
		}
		if msg.err != nil {
			m.status, m.statusErr = "loading "+msg.project+": "+friendlyDockerError(msg.err), true
			return m, nil
		}
		m.createDraft.OverrideRaw = msg.content
		m.createDraft.OverrideRawSet = true
		m.createDraft.OverrideLoaded = true
		m.status, m.statusErr = "loaded "+msg.project+" for editing", false
		return m, nil
	case createSelectedComposeFileMsg:
		if m.overlay != overlayCreate || m.createDraft.Mode != createModeCompose || m.createDraft.ComposeFile != msg.path {
			return m, nil
		}
		if msg.err != nil {
			m.status, m.statusErr = "loading "+msg.path+": "+friendlyDockerError(msg.err), true
			return m, nil
		}
		if m.createDraft.OverrideRawSet {
			return m, nil
		}
		serviceNames := allOverrideServiceNames(msg.content)
		if len(serviceNames) == 1 {
			m.createDraft.OverrideRaw = msg.content
			m.createDraft.OverrideRawSet = true
			m.createDraft.OverrideLoaded = true
			m.createDraft.OverrideRawBase = true
			// Don't clobber fields the user already started editing with this
			// (possibly slower, over SSH) load's version — see createDraft's
			// baseline. The structural OverrideRaw/OverrideRawSet/... fields
			// above are still recorded regardless, so the eventual save-back
			// knows this is a real base-file-defined service either way.
			if !m.createDraft.composeContentChanged() {
				m.createDraft.loadFields(msg.content)
				m.revalidateCreateField()
			}
			m.status, m.statusErr = "loaded compose service from "+filepath.Base(msg.path), false
			return m, nil
		}
		if len(serviceNames) <= 1 {
			return m, nil
		}
		m.createDraft.OverrideRaw = msg.content
		m.createDraft.OverrideRawSet = true
		m.createDraft.OverrideLoaded = true
		m.createDraft.OverrideRawBase = true
		if !m.createDraft.composeContentChanged() {
			m.createDraft.loadFields(msg.content)
			m.revalidateCreateField()
		}
		m.status, m.statusErr = "loaded compose stack from "+filepath.Base(msg.path), false
		return m, nil
	case createFileBrowseMsg:
		m.createFileLoading = false
		m.createFileCursor = 0
		if msg.err != nil {
			m.createFileErr = msg.err.Error()
			m.createFiles = nil
			return m, nil
		}
		m.createBrowseDir = msg.dir
		m.createFiles = msg.entries
		m.createFileErr = ""
		return m, nil
	case openDoneMsg:
		if msg.err != nil {
			m.status, m.statusErr = "open "+msg.label+": "+msg.err.Error(), true
		}
		return m, nil
	case execShellDoneMsg:
		// The user directly saw whatever docker printed on the real
		// terminal during the handoff, so a non-nil err here (which could
		// just as easily be the shell's own last-command exit status as a
		// genuine launch failure — the two look identical to cmd.Run())
		// is reported informationally, not as an alarming error.
		if msg.err != nil {
			m.status, m.statusErr = "shell in "+msg.name+" exited: "+msg.err.Error(), false
		} else {
			m.status, m.statusErr = "closed shell in "+msg.name, false
		}
		return m, m.refreshCmd()
	case systemSwitchMsg:
		if msg.err != nil {
			m.status, m.statusErr = "system: "+msg.err.Error(), true
			return m, nil
		}
		m.cleanup()
		m.provider = msg.provider
		m.activeSystem = msg.system.ID
		m.connectedSystem = msg.system
		m.systemEpoch++
		m.activityLog = nil
		m.overlay = overlayNone
		m.resetDockerState()
		m.saveSettings()
		m.status, m.statusErr = "system: "+msg.system.Name, false
		return m, tea.Batch(m.refreshCmd(), m.startEventsCmd())
	case systemTunnelMsg:
		if msg.err != nil {
			m.status, m.statusErr = "system: "+msg.err.Error(), true
			return m, nil
		}
		if msg.test {
			m.status, m.statusErr = "SSH tunnel ready; testing "+msg.system.Name, false
			return m, m.providerTestCmd(msg.system)
		}
		m.status, m.statusErr = "SSH tunnel ready; switching to "+msg.system.Name, false
		return m, m.providerSwitchCmd(msg.system)
	case systemTestMsg:
		if msg.err != nil {
			m.status, m.statusErr = "test "+msg.system.Name+": "+friendlyDockerError(msg.err), true
			return m, nil
		}
		m.status, m.statusErr = "test "+msg.system.Name+": connected", false
		return m, nil
	case tea.MouseMsg:
		return m.handleMouse(msg)
	case tea.KeyMsg:
		if m.overlay != overlayNone {
			return m.handleOverlayKey(msg)
		}
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.cleanup()
		return m, tea.Quit
	case "tab":
		if !m.logsExpanded || m.compactLayout() {
			m.focus = (m.focus + 1) % 3
		}
	case "shift+tab":
		if !m.logsExpanded || m.compactLayout() {
			m.focus = (m.focus + 2) % 3
		}
	case "left":
		if !m.logsExpanded || m.compactLayout() {
			m.focus = (m.focus + 2) % 3
		}
	case "right":
		if !m.logsExpanded || m.compactLayout() {
			m.focus = (m.focus + 1) % 3
		}
	case "L":
		if m.mode == activityLogs {
			m.logsExpanded = !m.logsExpanded
			if m.logsExpanded {
				m.focus = paneActivity
			}
		}
	case "j", "down":
		switch {
		case m.focus == paneActivity && m.mode == activityProblems:
			m.moveProblemCursor(1)
		case m.focus == paneActivity && m.mode == activityLogs:
			m.scrollLogs(1)
		case m.focus == paneInspector:
			m.moveInspectorCursor(1)
		case m.focus == paneTree:
			return m, m.focusTreeIndex(m.cursor + 1)
		}
		return m, nil
	case "k", "up":
		switch {
		case m.focus == paneActivity && m.mode == activityProblems:
			m.moveProblemCursor(-1)
		case m.focus == paneActivity && m.mode == activityLogs:
			m.scrollLogs(-1)
		case m.focus == paneInspector:
			m.moveInspectorCursor(-1)
		case m.focus == paneTree:
			return m, m.focusTreeIndex(m.cursor - 1)
		}
		return m, nil
	case "pgdown":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.scrollLogs(max(1, m.logVisibleRows()-1))
			return m, nil
		}
	case "pgup":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.scrollLogs(-max(1, m.logVisibleRows()-1))
			return m, nil
		}
	case "home":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.logFollow = false
			m.logScroll = 0
			m.saveLogViewState()
			return m, nil
		}
	case "end", "f":
		if m.mode == activityLogs {
			m.focus = paneActivity
			m.followLogs()
			return m, nil
		}
	case "esc":
		if m.focus == paneTree && m.filter != "" {
			cmd := m.applyTreeFilter("")
			return m, cmd
		}
		if m.mode == activityLogs && (strings.TrimSpace(m.logFilter) != "" || m.logLevel != logSeverityAll) {
			m.clearLogFilter()
			return m, nil
		}
	case "n":
		return m, m.openCreateOverlay()
	case " ":
		if m.focus == paneTree {
			if row := m.currentRow(); row != nil && row.kind == rowProject {
				m.collapsed[row.project] = !m.collapsed[row.project]
				previousCursor := m.cursor
				m.rows = m.buildRows()
				return m, m.restoreFocusedTreeRow(previousCursor, false)
			}
		} else if m.mode == activityLogs {
			m.focus = paneActivity
			if m.logFollow {
				m.pauseLogs()
			} else {
				m.followLogs()
			}
			return m, nil
		}
	case "enter":
		if m.focus == paneActivity && m.mode == activityProblems {
			return m.selectProblem(m.problemCursor)
		}
		if m.focus == paneInspector {
			if row, ok := m.currentInspectorFieldRow(); ok {
				if row.restartPolicy {
					return m.openRestartPolicy()
				}
				if row.resourceLimit != "" {
					return m.openResourceLimit(row.resourceLimit)
				}
			}
			return m.openInspectorDetail()
		}
		if m.focus == paneTree {
			if row := m.currentRow(); row != nil {
				if row.kind == rowProject {
					m.collapsed[row.project] = !m.collapsed[row.project]
					previousCursor := m.cursor
					m.rows = m.buildRows()
					return m, m.restoreFocusedTreeRow(previousCursor, false)
				}
				if row.container != nil {
					return m, m.loadSelectedCmd()
				}
			}
		}
	case "/":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.focus = paneActivity
			m.openLogFilter()
			return m, nil
		}
		m.openTreeFilter()
	case "a":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.setLogSeverityFilter(logSeverityAll)
			return m, nil
		}
		if m.focus == paneActivity && m.mode == activityProblems {
			return m.startAIAnalysis()
		}
	case "e":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.setLogSeverityFilter(logSeverityErrors)
			return m, nil
		}
		if selected := m.selectedContainer(); selected != nil && selected.IsRunning() {
			return m, m.execShellCmd(*selected)
		}
	case "w":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.setLogSeverityFilter(logSeverityWarnings)
			return m, nil
		}
	case "i":
		if m.focus == paneActivity && m.mode == activityLogs {
			m.setLogSeverityFilter(logSeverityInfo)
			return m, nil
		}
	case "?":
		m.openHelp()
	case "A":
		return m.openAboutOverlay()
	case "d":
		return m.openDashboardOverlay()
	case "T":
		m.openThemePicker()
	case ",", "ctrl+,":
		m.openSettingsOverlay()
	case "S":
		m.openSystemsOverlay()
	case "ctrl+k":
		m.overlay = overlayCommandPalette
		m.commandFilter = ""
		m.commandCursor = 0
	case "c":
		if m.focus == paneInspector {
			if row, ok := m.currentInspectorFieldRow(); ok {
				m.status, m.statusErr = "copied "+strings.ToLower(row.label)+" "+short(row.value, 48), false
				return m, copyTextCmd(row.value)
			}
		}
		if m.focus == paneActivity && m.mode == activityLogs {
			lines := m.visibleLogLines()
			if len(lines) == 0 {
				m.status, m.statusErr = "no log lines to copy", true
				return m, nil
			}
			text := strings.Join(lines, "\n")
			m.status, m.statusErr = fmt.Sprintf("copied %d log line(s)", len(lines)), false
			return m, copyTextCmd(text)
		}
		m.openCopyOverlay()
	case "E":
		return m.openActivityLog()
	case "t":
		return m.openTemplates()
	case "o":
		m.openOpenOverlay()
	case "alt+r":
		return m, m.actionCmd(actions.Restart, "restart")
	case "alt+p":
		return m, m.actionCmd(actions.Pause, m.pauseLabel())
	case "r":
		return m, m.refreshCmd()
	case "s":
		return m, m.actionCmd(actions.StartStop, m.startStopLabel())
	case "l":
		m.focus = paneActivity
		m.mode = activityLogs
		if row := m.currentRow(); row != nil && row.kind == rowProject {
			return m, m.openStackLogs(row.project)
		}
		if m.selected != nil {
			return m, m.startLogsCmd(m.selected.ID)
		}
	case "p":
		m.focus = paneActivity
		m.mode = activityProblems
		m.syncProblemCursor()
	case "g":
		m.focus = paneActivity
		m.mode = activityStats
		if selected := m.selectedContainer(); selected != nil {
			m.selectedID = selected.ID
			m.statsLoading = true
			m.statsErr = nil
			return m, m.loadStatsCmd(selected.ID)
		}
	case "D":
		m.captureDeleteTarget()
		// Same two entry points "m" (edit) already has — see that case's
		// own comment for the reasoning. Delete is more dangerous than
		// edit (irreversible, removes real files), so if ambiguous scope
		// was worth asking about there, it's worth at least as much here.
		if row := m.currentRow(); row != nil && row.kind == rowProject {
			m.overlay = overlayDeleteStackConfirm
			return m, nil
		}
		m.openDeleteForSelectedContainer()
	case "u":
		if selected := m.selectedContainer(); selected != nil {
			m.overlay = overlayReplicate
		}
	case "C":
		if selected := m.selectedContainer(); selected != nil {
			m.openCloneOverlay()
		}
	case "y":
		// A project/folder row selected does nothing yet — reserved for a
		// future whole-Compose-project yank (see internal/clipboard's own
		// doc comment); a specific container is always yankable, compose-
		// managed or not, since v1 clones its runtime config either way.
		if selected := m.selectedContainer(); selected != nil {
			return m, m.yankSelectedCmd(selected.ID)
		}
	case "P":
		// Lowercase p is already "show problems" — P (still a real vim
		// paste variant) is Paste instead. See internal/clipboard's paste
		// review flow (paste.go).
		return m, m.preparePastePlanCmd()
	case "m":
		return m.openEditSelection()
	}
	return m, nil
}

// openDeleteForSelectedContainer opens the delete confirm for the selected
// container — through the scope warning first when it belongs to a stack with
// other services, since deleting one service then also touches the shared
// compose file. Both the D key and the command palette go through here.
func (m *Model) openDeleteForSelectedContainer() {
	selected := m.selectedContainer()
	if selected == nil {
		return
	}
	if selected.Compose.Project != "" && siblingServiceCount(m.snapshot, selected.Compose.Project) > 1 {
		m.overlay = overlayDeleteScope
		return
	}
	m.overlay = overlayDelete
}

func (m Model) openEditSelection() (tea.Model, tea.Cmd) {
	if row := m.currentRow(); row != nil && row.kind == rowProject {
		cmd := m.openEditWholeStackOverlay(row.project)
		return m, cmd
	}
	if selected := m.selectedContainer(); selected != nil {
		if selected.Compose.Project != "" && siblingServiceCount(m.snapshot, selected.Compose.Project) > 1 {
			m.overlay = overlayEditScope
			return m, nil
		}
		cmd := m.openEditOverlay()
		return m, cmd
	}
	return m, nil
}

func (m *Model) openTreeFilter() {
	m.focus = paneTree
	m.overlay = overlayFilter
	m.filterDraft = m.filter
}

func (m *Model) applyTreeFilter(query string) tea.Cmd {
	m.filter = strings.TrimSpace(query)
	m.rows = m.buildRows()
	if m.focusedTreeKey.valid && m.moveTreeCursorToKey(m.focusedTreeKey) {
		return m.applyFocusedTreeRow()
	}
	// A filtered-out selection gives way to the first actual match.
	m.focusedTreeKey = treeRowKey{}
	return m.restoreFocusedTreeRow(0, true)
}

func (m Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.overlay {
	case overlayFilter:
		switch msg.String() {
		case "esc":
			m.overlay = overlayNone
			m.filterDraft = ""
		case "enter":
			m.overlay = overlayNone
			cmd := m.applyTreeFilter(m.filterDraft)
			return m, cmd
		case "backspace":
			m.filterDraft = dropLastRune(m.filterDraft)
		case "ctrl+u":
			m.filterDraft = ""
		default:
			if len(msg.Runes) > 0 {
				m.filterDraft += string(msg.Runes)
			}
		}
	case overlayLogFilter:
		// Live filter: every keystroke re-applies logDraft as the active
		// filter (applyLiveLogFilter) — there's no separate draft-vs-
		// applied state anymore. enter just stops editing, keeping
		// whatever's currently live; esc always clears (same as pressing
		// esc from plain log navigation with a filter already set — see
		// the top-level "esc" case), for one consistent meaning of esc
		// rather than "cancel" while editing and "clear" otherwise.
		switch msg.String() {
		case "esc":
			m.clearLogFilter()
			m.overlay = overlayNone
		case "enter":
			m.overlay = overlayNone
		case "backspace":
			m.logDraft = dropLastRune(m.logDraft)
			m.applyLiveLogFilter()
		case "ctrl+u":
			m.logDraft = ""
			m.applyLiveLogFilter()
		default:
			if len(msg.Runes) > 0 {
				m.logDraft += string(msg.Runes)
				m.applyLiveLogFilter()
			}
		}
	case overlayHelp:
		m.handleHelpKey(msg)
	case overlayAppLog:
		switch msg.String() {
		case "esc", "q":
			m.overlay = overlayNone
		case "c":
			if len(m.appLogLines) == 0 {
				m.status, m.statusErr = "nothing in app log to copy", true
				return m, nil
			}
			m.appLogCopied = true
			m.status, m.statusErr = "copied app log", false
			return m, copyTextCmd(strings.Join(m.appLogLines, "\n"))
		case "j", "down":
			m.scrollAppLog(1)
		case "k", "up":
			m.scrollAppLog(-1)
		case "pgdown":
			m.scrollAppLog(max(1, m.appLogBodyBudget()-1))
		case "pgup":
			m.scrollAppLog(-max(1, m.appLogBodyBudget()-1))
		case "g", "home":
			m.scrollAppLog(-len(m.appLogLines))
		case "G", "end":
			m.scrollAppLog(len(m.appLogLines))
		}
	case overlayChangelog:
		switch msg.String() {
		case "esc", "q":
			m.overlay = overlaySettings // back to where it was opened from
		case "j", "down":
			m.scrollChangelog(1)
		case "k", "up":
			m.scrollChangelog(-1)
		case "pgdown", " ":
			m.scrollChangelog(max(1, m.changelogBodyBudget()-1))
		case "pgup":
			m.scrollChangelog(-max(1, m.changelogBodyBudget()-1))
		case "g", "home":
			m.scrollChangelog(-m.changelogLineCount())
		case "G", "end":
			m.scrollChangelog(m.changelogLineCount())
		}
	case overlayAbout:
		if msg.String() == "esc" || msg.String() == "q" || msg.String() == "A" {
			if m.aboutFromSettings {
				m.aboutFromSettings = false
				m.overlay = overlaySettings
			} else {
				m.overlay = overlayNone
			}
		}
	case overlayDashboard:
		switch msg.String() {
		case "esc", "q", "d":
			m.overlay = overlayNone
		case "j", "down":
			m.dashboardMoveCursor(1)
		case "k", "up":
			m.dashboardMoveCursor(-1)
		case "enter":
			return m.dashboardOpenSelected()
		case "p":
			return m.dashboardOpenProblems()
		case "s":
			m.dashboardCycleSort()
		case "g":
			m.dashboardToggleGrouping()
		case "left", "h":
			m.cycleDashboardGraphStyle(-1)
		case "right", "l":
			m.cycleDashboardGraphStyle(1)
		}
	case overlayCommandPalette:
		return m.handleCommandPaletteKey(msg)
	case overlayThemePicker:
		wasWatching := m.omarchyWatching
		switch m.themes.Update(msg) {
		case tideui.ThemePickerConfirm:
			m.theme = m.themes.ConfirmedTheme()
			m.overlay = overlayNone
			m.saveSettings()
			if !m.statusErr {
				m.status, m.statusErr = "theme: "+m.theme.Name, false
			}
		case tideui.ThemePickerCancel:
			m.theme = m.themes.ConfirmedTheme()
			m.overlay = overlayNone
		default:
			m.theme = m.themes.PreviewTheme()
		}
		if isMatchOmarchy(m.theme.Name) && !wasWatching {
			m.omarchyWatching = true
			m.omarchySig = ""
			return m, tea.Batch(setTermColorsCmd(m.theme), tickOmarchyTheme())
		}
		return m, setTermColorsCmd(m.theme)
	case overlaySettings:
		return m.handleSettingsKey(msg)
	case overlaySystems:
		return m.handleSystemsKey(msg)
	case overlayCopy:
		return m.handleCopyKey(msg)
	case overlayOpen:
		return m.handleOpenKey(msg)
	case overlayCreate:
		return m.handleCreateKey(msg)
	case overlayDelete:
		return m.handleDeleteKey(msg)
	case overlayReplicate:
		return m.handleReplicateKey(msg)
	case overlayUpdate:
		return m.handleUpdateKey(msg)
	case overlayEditScope:
		return m.handleEditScopeKey(msg)
	case overlayDeleteScope:
		return m.handleDeleteScopeKey(msg)
	case overlayDeleteStackConfirm:
		return m.handleDeleteStackConfirmKey(msg)
	case overlayImageCuration:
		return m.handleImageCurationKey(msg)
	case overlayNetworkCuration:
		return m.handleNetworkCurationKey(msg)
	case overlayVolumeCuration:
		return m.handleVolumeCurationKey(msg)
	case overlayComposeCuration:
		return m.handleComposeCurationKey(msg)
	case overlayInspectorDetail:
		return m.handleInspectorDetailKey(msg)
	case overlayPaste:
		return m.handlePasteKey(msg)
	case overlayHostPowerConfirm:
		return m.handleHostPowerConfirmKey(msg)
	case overlayHostPowerPassword:
		return m.handleHostPowerPasswordKey(msg)
	case overlayRestoreComposeConfirm:
		return m.handleRestoreComposeConfirmKey(msg)
	case overlayRestartPolicy:
		return m.handleRestartPolicyKey(msg)
	case overlayResourceLimit:
		return m.handleResourceLimitKey(msg)
	case overlayActivity:
		return m.handleActivityKey(msg)
	case overlayTemplates:
		return m.handleTemplatesKey(msg)
	}
	return m, nil
}

// handleEditScopeKey answers the warn-and-offer prompt shown when "m" is
// pressed on an individual container that's part of a multi-service
// project (see the "m" case above and openEditWholeStackOverlay's doc
// comment) — enter/e proceeds exactly as a genuinely single-service
// project always has (openEditOverlay), "s" escalates to editing the
// whole stack at once, esc backs out with no change.
func (m Model) handleEditScopeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.overlay = overlayNone
	case "enter", "e":
		m.overlay = overlayNone
		return m, m.openEditOverlay()
	case "s":
		project := ""
		if selected := m.selectedContainer(); selected != nil {
			project = selected.Compose.Project
		}
		m.overlay = overlayNone
		return m, m.openEditWholeStackOverlay(project)
	}
	return m, nil
}

// handleDeleteKey gates the Delete confirmation the same way Systems' own
// destructive delete does (systemModeDelete): esc/n/q cancels, y proceeds.
func (m *Model) captureDeleteTarget() {
	m.deleteContainer = m.selectedContainer()
	m.deleteProject, m.deleteFiles = "", nil
	if row := m.currentRow(); row != nil && row.kind == rowProject {
		m.deleteProject = row.project
		m.deleteFiles = m.resolveProjectComposeFiles(row.project)
	}
}

func (m Model) deleteSelectedContainer() *domain.Container {
	if m.deleteContainer != nil {
		return m.deleteContainer
	}
	return m.selectedContainer()
}

func (m Model) handleDeleteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "n", "q":
		m.overlay = overlayNone
		m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	case "y":
		m.overlay = overlayNone
		return m.startDelete()
	}
	return m, nil
}

// deleteStackTargetProject resolves which project overlayDeleteScope/
// overlayDeleteStackConfirm target: either the project/folder row the
// cursor is still on (the direct entry point — the tree doesn't navigate
// while an overlay is open, so this stays valid), or the currently
// selected container's own project (reached via overlayDeleteScope's "s"
// escalation) — same resolution shape handleEditScopeKey's "s" case
// already uses.
func (m Model) deleteStackTargetProject() string {
	if m.deleteProject != "" {
		return m.deleteProject
	}
	if m.deleteContainer != nil {
		return m.deleteContainer.Compose.Project
	}
	if row := m.currentRow(); row != nil && row.kind == rowProject {
		return row.project
	}
	if selected := m.selectedContainer(); selected != nil {
		return selected.Compose.Project
	}
	return ""
}

// handleDeleteScopeKey answers the warn-and-offer prompt shown when "D"
// targets an individual container that's part of a multi-service project
// — see the "D" case and defaultApplyComposeDeleteStack's doc comment.
// enter/d proceeds exactly as a genuinely single-service project always
// has (overlayDelete), "s" moves to the itemized whole-stack confirm
// (overlayDeleteStackConfirm) rather than deleting immediately — a
// second confirm step, not a shortcut past one, since this is
// irreversible.
func (m Model) handleDeleteScopeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.overlay = overlayNone
		m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	case "enter", "d":
		m.overlay = overlayDelete
	case "s":
		m.deleteProject = m.deleteStackTargetProject()
		m.deleteFiles = m.resolveProjectComposeFiles(m.deleteProject)
		m.overlay = overlayDeleteStackConfirm
	}
	return m, nil
}

// handleDeleteStackConfirmKey answers the itemized whole-stack delete
// confirm (overlayDeleteStackConfirm) — reached either directly from the
// project/folder row or via overlayDeleteScope's "s".
func (m Model) handleDeleteStackConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "n", "q":
		m.overlay = overlayNone
		m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	case "y":
		project := m.deleteStackTargetProject()
		m.overlay = overlayNone
		return m.startDeleteStack(project)
	}
	return m, nil
}

func (m Model) handleReplicateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "n", "q":
		m.overlay = overlayNone
	case "y":
		m.overlay = overlayNone
		return m.startReplicate()
	}
	return m, nil
}

// startDelete dispatches to the Compose (real removal: stop/remove the
// container, delete the service's definition — override and/or base file
// block) or standalone (real container removal) path depending on the
// selected container, mirroring the same Compose-vs-standalone test
// defaultCreateDraft already uses.
func (m Model) startDelete() (tea.Model, tea.Cmd) {
	selected := m.deleteSelectedContainer()
	m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	if selected == nil {
		return m, nil
	}
	if selected.Compose.Project != "" {
		system := m.activeSystemConfig()
		if system.Kind == "demo" {
			m.status, m.statusErr = "Compose actions are unavailable in demo mode", true
			return m, nil
		}
		spec, err := composeSpecForSelected(selected, system)
		if err != nil {
			m.status, m.statusErr = "delete "+selected.Compose.Service+": "+err.Error(), true
			return m, nil
		}
		m.busy = true
		m.status, m.statusErr = "deleting "+selected.Compose.Service+"…", false
		return m, m.deleteComposeCmd(spec)
	}
	provider := m.provider
	id := selected.ID
	label := "delete " + selected.DisplayName()
	m.busy = true
	m.status, m.statusErr = "deleting "+selected.DisplayName()+"…", false
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return actionDoneMsg{label: label, err: provider.RemoveContainer(ctx, id, true)}
	}
}

// startDeleteStack dispatches the whole-project delete — mirrors
// startDelete's compose branch, but keyed on a project name rather than a
// specific selected container's own service, since this is reached
// either from the project/folder row directly (no container selected at
// all) or from overlayDeleteScope's "s" escalation.
func (m Model) startDeleteStack(project string) (tea.Model, tea.Cmd) {
	files := m.deleteFiles
	if m.deleteProject == "" {
		files = m.resolveProjectComposeFiles(project)
	}
	m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	system := m.activeSystemConfig()
	if system.Kind == "demo" {
		m.status, m.statusErr = "Compose deletion is unavailable in demo mode", true
		return m, nil
	}
	if len(files) == 0 {
		m.status, m.statusErr = "delete stack "+project+": could not resolve a compose file", true
		return m, nil
	}
	spec := composeCreateSpec{
		Project:         project,
		BaseFile:        files[0],
		AdditionalFiles: files[1:],
		System:          system,
	}
	m.busy = true
	m.status, m.statusErr = "deleting stack "+project+"…", false
	return m, m.deleteStackCmd(spec)
}

// startReplicate dispatches to the Compose (pull + up -d) or standalone
// path. Standalone goes through the same replaceContainerInPlace sequence
// "edit" uses (pull, create a stopped replacement under a temp name, only
// then remove the original, rename, start) instead of removing the
// original before anything has proven it can be recreated — a pull
// succeeding is no guarantee the create that follows will (port conflicts,
// invalid mount/network config, a daemon disconnect mid-sequence, ...), and
// removing first would leave the user with neither container when it
// doesn't.
func (m Model) startReplicate() (tea.Model, tea.Cmd) {
	selected := m.selectedContainer()
	if selected == nil {
		return m, nil
	}
	if selected.Compose.Project != "" {
		system := m.activeSystemConfig()
		if system.Kind == "demo" {
			m.status, m.statusErr = "Compose actions are unavailable in demo mode", true
			return m, nil
		}
		spec, err := composeSpecForSelected(selected, system)
		if err != nil {
			m.status, m.statusErr = "replicate "+selected.Compose.Service+": "+err.Error(), true
			return m, nil
		}
		m.busy = true
		m.status, m.statusErr = "replicating "+selected.Compose.Service+"…", false
		return m, m.replicateComposeCmd(spec)
	}
	provider, id := m.provider, selected.ID
	image := selected.Image
	label := "replicate " + selected.DisplayName()
	progress := make(chan string, 16)
	m.busy = true
	m.actionProgress = progress
	m.actionProgressText = "pulling " + image + "…"
	m.status, m.statusErr = "pulling "+image+"…", false
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		container, err := provider.Container(ctx, id)
		if err == nil && container.ID != id {
			err = errors.New("container is no longer available")
		}
		if err == nil {
			_, err = replaceContainerInPlace(ctx, provider, id, standaloneSpec(container), true, progress)
		}
		return actionDoneMsg{label: label, err: err}
	}

}

// restartPolicyOptions is the fixed, ordered list the overlayRestartPolicy
// picker presents — the four values Docker accepts for a restart policy.
// restartPolicyIndex maps a container's current RestartPolicy string back to
// an index, defaulting to "no" when it's empty (Docker reports no policy as
// "no") or something this app doesn't recognize.
var restartPolicyOptions = []string{"no", "always", "unless-stopped", "on-failure"}

func restartPolicyIndex(policy string) int {
	for i, option := range restartPolicyOptions {
		if option == policy {
			return i
		}
	}
	return 0 // "no"
}

// openRestartPolicy opens the picker for the selected container's restart
// policy, preselecting its current value. Reached from Enter on the
// Inspector's "Restart" field (handleKey's enter case) — the field that
// previously only opened the read-only value viewer.
func (m Model) openRestartPolicy() (tea.Model, tea.Cmd) {
	if m.selectedContainer() == nil {
		return m, nil
	}
	m.restartPolicyCursor = restartPolicyIndex(m.selected.RestartPolicy)
	m.overlay = overlayRestartPolicy
	return m, nil
}

func (m *Model) moveRestartPolicyCursor(delta int) {
	m.restartPolicyCursor = modIndex(m.restartPolicyCursor+delta, len(restartPolicyOptions))
}

// handleRestartPolicyKey drives overlayRestartPolicy: up/down/j/k move the
// selection, enter applies it to the container, esc/q/n cancels.
func (m Model) handleRestartPolicyKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "n":
		m.overlay = overlayNone
	case "up", "k":
		m.moveRestartPolicyCursor(-1)
	case "down", "j", "tab":
		m.moveRestartPolicyCursor(1)
	case "enter":
		return m.applyRestartPolicy()
	}
	return m, nil
}

// applyRestartPolicy writes the currently-selected policy to the selected
// container via the provider. "on-failure" preserves the container's
// existing retry cap (Docker only honors MaximumRetryCount for on-failure);
// every other policy passes 0, which Docker ignores.
func (m Model) applyRestartPolicy() (tea.Model, tea.Cmd) {
	selected := m.selectedContainer()
	if selected == nil {
		m.overlay = overlayNone
		return m, nil
	}
	policy := restartPolicyOptions[m.restartPolicyCursor]
	maxRetries := 0
	if policy == "on-failure" {
		maxRetries = selected.RestartMaxRetries
	}
	provider, id := m.provider, selected.ID
	label := "restart policy " + policy
	m.overlay = overlayNone
	m.busy = true
	m.status, m.statusErr = "setting restart policy to "+policy+"…", false
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return actionDoneMsg{label: label, err: provider.UpdateRestartPolicy(ctx, id, policy, maxRetries)}
	}
}

// parseMemoryBytes parses Docker's `--memory` syntax: a bare byte count or a
// number with a binary suffix (b/k/m/g/t, case-insensitive). 0 is a valid
// "no limit". Returns the count in bytes.
func parseMemoryBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("memory limit is required")
	}
	mult := int64(1)
	switch s[len(s)-1] {
	case 'b', 'B':
		s = s[:len(s)-1]
	case 'k', 'K':
		mult = 1024
		s = s[:len(s)-1]
	case 'm', 'M':
		mult = 1024 * 1024
		s = s[:len(s)-1]
	case 'g', 'G':
		mult = 1024 * 1024 * 1024
		s = s[:len(s)-1]
	case 't', 'T':
		mult = 1024 * 1024 * 1024 * 1024
		s = s[:len(s)-1]
	}
	s = strings.TrimSpace(s)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("invalid memory %q: use bytes or a number with a b/k/m/g/t suffix", s)
	}
	return int64(f * float64(mult)), nil
}

// parseNanoCPUs parses a CPU limit expressed in cores ("0.5", "1", "2") into
// billionths of a core (NanoCPUs), matching Docker's `--cpus` unit. 0 means
// no limit.
func parseNanoCPUs(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("cpu limit is required")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("invalid cpu %q: use cores like 0.5, 1, 2 (0 = no limit)", s)
	}
	return int64(f * 1e9), nil
}

// formatMemoryBytes renders a byte count human-readably for the Inspector:
// "unlimited" at 0, otherwise the largest whole binary unit ("512 MiB",
// "1.5 GiB") — no decimal when the value divides evenly.
func formatMemoryBytes(n int64) string {
	if n <= 0 {
		return "unlimited"
	}
	const unit = int64(1024)
	div := int64(1)
	suffix := "B"
	for _, u := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if n < div*unit {
			break
		}
		div *= unit
		suffix = u
	}
	if n%div == 0 {
		return fmt.Sprintf("%d %s", n/div, suffix)
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), suffix)
}

// formatNanoCPUs renders NanoCPUs as a decimal core count ("1.5 cores"), or
// "unlimited" at 0.
func formatNanoCPUs(n int64) string {
	if n <= 0 {
		return "unlimited"
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/1e9), "0"), ".") + " cores"
}

// resourceLimitDraft seeds the resource editor's draft from a current value in
// the form parse accepts back: CPU as a decimal core count, memory as a raw
// byte count.
func resourceLimitDraft(kind string, n int64) string {
	if kind == "cpu" {
		return strconv.FormatFloat(float64(n)/1e9, 'f', -1, 64)
	}
	return strconv.FormatInt(n, 10)
}

// openResourceLimit opens the resource editor for an Inspector Limits field
// ("cpu" or "memory"), preseeded with the container's current value.
func (m Model) openResourceLimit(kind string) (tea.Model, tea.Cmd) {
	selected := m.selectedContainer()
	if selected == nil || (kind != "cpu" && kind != "memory") {
		return m, nil
	}
	m.resourceLimitKind = kind
	m.resourceLimitErr = ""
	if kind == "cpu" {
		m.resourceLimitDraft = resourceLimitDraft(kind, selected.NanoCPUs)
	} else {
		m.resourceLimitDraft = resourceLimitDraft(kind, selected.MemoryBytes)
	}
	m.overlay = overlayResourceLimit
	return m, nil
}

// handleResourceLimitKey drives overlayResourceLimit: a single-line text input
// parsed on apply (enter); esc/q cancels.
func (m Model) handleResourceLimitKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.overlay = overlayNone
		m.resourceLimitKind = ""
		m.resourceLimitDraft = ""
		m.resourceLimitErr = ""
	case "enter":
		return m.applyResourceLimit()
	case "backspace":
		m.resourceLimitDraft = dropLastRune(m.resourceLimitDraft)
	case "ctrl+u":
		m.resourceLimitDraft = ""
	default:
		if len(msg.Runes) > 0 {
			m.resourceLimitDraft += string(msg.Runes)
		}
	}
	return m, nil
}

// applyResourceLimit parses the draft and writes the CPU/memory limit to the
// container. A parse error keeps the overlay open and surfaces the message
// inside it (resourceLimitErr); success closes it and reuses actionDoneMsg's
// status/refresh path.
func (m Model) applyResourceLimit() (tea.Model, tea.Cmd) {
	selected := m.selectedContainer()
	if selected == nil {
		m.overlay = overlayNone
		m.resourceLimitKind = ""
		return m, nil
	}
	kind := m.resourceLimitKind
	memoryBytes, nanoCPUs := selected.MemoryBytes, selected.NanoCPUs
	label := ""
	var err error
	switch kind {
	case "cpu":
		nanoCPUs, err = parseNanoCPUs(m.resourceLimitDraft)
		label = "cpu limit " + formatNanoCPUs(nanoCPUs)
	case "memory":
		memoryBytes, err = parseMemoryBytes(m.resourceLimitDraft)
		label = "memory limit " + formatMemoryBytes(memoryBytes)
	default:
		m.overlay = overlayNone
		m.resourceLimitKind = ""
		return m, nil
	}
	if err != nil {
		m.resourceLimitErr = err.Error()
		return m, nil
	}
	provider, id := m.provider, selected.ID
	m.overlay = overlayNone
	m.resourceLimitKind = ""
	m.resourceLimitDraft = ""
	m.resourceLimitErr = ""
	m.busy = true
	m.status, m.statusErr = "setting "+label+"…", false
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return actionDoneMsg{label: label, err: applyContainerResources(ctx, provider, id, memoryBytes, nanoCPUs)}
	}
}

// applyContainerResources updates a container's limits and then re-inspects it.
// Docker's update endpoint treats 0 as "leave unchanged", so asking for "no
// limit" can succeed on the wire yet change nothing; comparing the inspected
// values turns that silent no-op into an error the user can act on.
func applyContainerResources(ctx context.Context, provider app.Provider, id domain.ResourceID, memoryBytes, nanoCPUs int64) error {
	if err := provider.UpdateContainerResources(ctx, id, memoryBytes, nanoCPUs); err != nil {
		return err
	}
	got, err := provider.Container(ctx, id)
	if err != nil {
		return nil // the update itself succeeded; just can't confirm it
	}
	if got.MemoryBytes != memoryBytes || got.NanoCPUs != nanoCPUs {
		return fmt.Errorf("the daemon kept memory %s and cpu %s; Docker may ignore 0 on an in-place update, so use Edit (m) to recreate the container without a limit",
			formatMemoryBytes(got.MemoryBytes), formatNanoCPUs(got.NanoCPUs))
	}
	return nil
}

func (m Model) handleCopyKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "c":
		m.overlay = overlayNone
	case "up", "k":
		m.moveCopyCursor(-1)
	case "down", "j", "tab":
		m.moveCopyCursor(1)
	case "enter":
		rows := m.copyRows()
		if len(rows) == 0 {
			m.overlay = overlayNone
			m.status, m.statusErr = "nothing to copy", true
			return m, nil
		}
		row := rows[clamp(m.copyCursor, 0, len(rows)-1)]
		m.overlay = overlayNone
		m.status, m.statusErr = "copied "+strings.ToLower(row.label)+" "+short(row.value, 48), false
		return m, copyTextCmd(row.value)
	}
	return m, nil
}

func (m Model) handleOpenKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "o":
		m.overlay = overlayNone
	case "up", "k":
		m.moveOpenCursor(-1)
	case "down", "j", "tab":
		m.moveOpenCursor(1)
	case "enter":
		rows := m.openRows()
		if len(rows) == 0 {
			m.overlay = overlayNone
			m.status, m.statusErr = "nothing to open", true
			return m, nil
		}
		row := rows[clamp(m.openCursor, 0, len(rows)-1)]
		m.overlay = overlayNone
		m.status, m.statusErr = "opening "+strings.ToLower(row.label)+" "+short(row.value, 48), false
		return m, openTargetCmd(row.label, row.target)
	}
	return m, nil
}

func (m Model) handleSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.settingsEditingField != "" {
		return m.handleSettingsTextEditKey(msg)
	}
	switch msg.String() {
	case "esc", "q", ",", "ctrl+,":
		if m.settingsPaneFocus && msg.String() == "esc" {
			m.settingsPaneFocus = false
			return m, nil
		}
		m.settingsDraft = m.settings
		m.settingsPaneFocus = false
		m.overlay = overlayNone
	case "up", "k":
		if m.settingsPaneFocus {
			m.moveSettingsCursor(-1)
		} else {
			m.moveSettingsSection(-1)
		}
	case "down", "j":
		if m.settingsPaneFocus {
			m.moveSettingsCursor(1)
		} else {
			m.moveSettingsSection(1)
		}
	case "tab":
		if m.settingsPaneFocus {
			m.moveSettingsCursor(1)
		} else {
			m.settingsPaneFocus = true
		}
	case "left", "h":
		if !m.settingsPaneFocus {
			return m, nil
		}
		rows := m.settingsRows()
		if row := rows[clamp(m.settingsCursor, 0, len(rows)-1)]; row.kind == settingsRowSetting && row.action == settingsActionNone {
			m.cycleSetting(m.settingsCursor, -1)
		} else {
			m.settingsPaneFocus = false
		}
	case "right", "l", "enter", " ":
		if !m.settingsPaneFocus {
			m.settingsPaneFocus = true
			return m, nil
		}
		rows := m.settingsRows()
		idx := clamp(m.settingsCursor, 0, len(rows)-1)
		row := rows[idx]
		switch row.action {
		case settingsActionCheckUpdate:
			m.updateChecking = true
			m.updateCheckErr = nil
			return m, m.checkForUpdateCmd(true)
		case settingsActionViewAppLog:
			m.overlay = overlayAppLog
			m.appLogScroll = max(0, len(m.appLogLines)-m.appLogBodyBudget())
			m.appLogCopied = false
			return m, nil
		case settingsActionViewChangelog:
			m.overlay = overlayChangelog
			m.changelogScroll = 0
			return m, nil
		case settingsActionOpenAbout:
			next, cmd := m.openAboutOverlay()
			opened := next.(Model)
			opened.aboutFromSettings = true // so closing About lands back here
			return opened, cmd
		}
		if row.kind == settingsRowText || row.kind == settingsRowSecretText {
			m.startSettingsTextEdit(row.label)
			return m, nil
		}
		m.cycleSetting(m.settingsCursor, 1)
	case "ctrl+s":
		m.saveSettingsDraft()
	}
	return m, nil
}

// startSettingsTextEdit opens inline editing for a settingsRowText/
// settingsRowSecretText row — draft seeded from its current stored value
// (including the actual secret for "AI API key", so backspacing edits it
// rather than always starting from scratch) with the cursor at the end.
func (m *Model) startSettingsTextEdit(label string) {
	m.settingsEditingField = label
	m.settingsEditDraft = m.settingsTextFieldValue(label)
	m.settingsEditCursor = len([]rune(m.settingsEditDraft))
}

func (m Model) settingsTextFieldValue(label string) string {
	switch label {
	case "AI model":
		return m.settingsDraft.AIModel
	case "AI API key":
		return m.settingsDraft.AIAPIKey
	case "AI base URL":
		return m.settingsDraft.AIBaseURL
	default:
		return ""
	}
}

func (m *Model) setSettingsTextFieldValue(label, value string) {
	switch label {
	case "AI model":
		m.settingsDraft.AIModel = value
	case "AI API key":
		m.settingsDraft.AIAPIKey = value
	case "AI base URL":
		m.settingsDraft.AIBaseURL = value
	}
}

// handleSettingsTextEditKey handles keys while settingsEditingField is
// set — a small text editor (typing, backspace/delete, left/right/home/end,
// ctrl+u to clear) mirroring the Create form's field-editing keys, scoped
// down to what a one-line settings value actually needs. Enter commits the
// draft back into settingsDraft; Esc discards it.
func (m Model) handleSettingsTextEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.settingsEditingField = ""
		m.settingsEditDraft = ""
		m.settingsEditCursor = 0
	case "enter":
		m.setSettingsTextFieldValue(m.settingsEditingField, m.settingsEditDraft)
		m.settingsEditingField = ""
		m.settingsEditDraft = ""
		m.settingsEditCursor = 0
	case "left":
		m.settingsEditCursor = max(0, m.settingsEditCursor-1)
	case "right":
		m.settingsEditCursor = min(len([]rune(m.settingsEditDraft)), m.settingsEditCursor+1)
	case "home", "ctrl+a":
		m.settingsEditCursor = 0
	case "end", "ctrl+e":
		m.settingsEditCursor = len([]rune(m.settingsEditDraft))
	case "backspace":
		runes := []rune(m.settingsEditDraft)
		if m.settingsEditCursor > 0 && m.settingsEditCursor <= len(runes) {
			runes = append(runes[:m.settingsEditCursor-1], runes[m.settingsEditCursor:]...)
			m.settingsEditDraft = string(runes)
			m.settingsEditCursor--
		}
	case "delete":
		runes := []rune(m.settingsEditDraft)
		if m.settingsEditCursor < len(runes) {
			runes = append(runes[:m.settingsEditCursor], runes[m.settingsEditCursor+1:]...)
			m.settingsEditDraft = string(runes)
		}
	case "ctrl+u":
		m.settingsEditDraft = ""
		m.settingsEditCursor = 0
	default:
		if len(msg.Runes) > 0 {
			runes := []rune(m.settingsEditDraft)
			cursor := clamp(m.settingsEditCursor, 0, len(runes))
			merged := append([]rune{}, runes[:cursor]...)
			merged = append(merged, msg.Runes...)
			merged = append(merged, runes[cursor:]...)
			m.settingsEditDraft = string(merged)
			m.settingsEditCursor = cursor + len(msg.Runes)
		}
	}
	return m, nil
}

// settingsEditValueWithCaret renders the in-progress edit for row with a
// caret at the cursor position — masked as bullets for settingsRowSecretText
// (a real password-style field, not just masked when idle), plain text
// otherwise. Mirrors systemFieldValueWithCaret's caret convention.
func (m Model) settingsEditValueWithCaret(row settingsRow) string {
	runes := []rune(m.settingsEditDraft)
	if row.kind == settingsRowSecretText {
		runes = []rune(strings.Repeat("•", len(runes)))
	}
	cursor := clamp(m.settingsEditCursor, 0, len(runes))
	withCaret := append([]rune{}, runes[:cursor]...)
	withCaret = append(withCaret, '|')
	withCaret = append(withCaret, runes[cursor:]...)
	return string(withCaret)
}

func (m Model) handleSystemsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.systemMode {
	case systemModeList:
		switch msg.String() {
		case "esc", "q", "S":
			m.overlay = overlayNone
		case "up", "k":
			m.moveSystemsCursor(-1)
		case "down", "j", "tab":
			m.moveSystemsCursor(1)
		case "enter":
			system := m.currentSystem()
			if err := validateSystem(system); err != nil {
				m.status, m.statusErr = "system: "+err.Error(), true
				return m, nil
			}
			m.status, m.statusErr = systemSwitchStatus(system), false
			return m, m.switchSystemCmd(system)
		case "t":
			system := m.currentSystem()
			if err := validateSystem(system); err != nil {
				m.status, m.statusErr = "test "+system.Name+": "+err.Error(), true
				return m, nil
			}
			m.status, m.statusErr = systemTestStatus(system), false
			return m, m.testSystemCmd(system)
		case "a":
			m.startAddSystem()
		case "e":
			m.startEditSystem()
		case "d":
			if len(m.systems) > 1 && m.currentSystem().ID != m.activeSystem {
				m.systemMode = systemModeDelete
			}
		}
	case systemModeEdit:
		switch msg.String() {
		case "esc":
			m.systemMode = systemModeList
		case "up":
			m.moveSystemField(-1)
		case "down", "tab":
			m.moveSystemField(1)
		case "k":
			if m.isSystemChoiceField() {
				m.moveSystemField(-1)
				return m, nil
			}
			m.editSystemFieldString("k")
		case "j":
			if m.isSystemChoiceField() {
				m.moveSystemField(1)
				return m, nil
			}
			m.editSystemFieldString("j")
		case "left":
			if m.isSystemChoiceField() {
				m.cycleSystemChoice()
			} else {
				m.moveSystemCursor(-1)
			}
		case "right":
			if m.isSystemChoiceField() {
				m.cycleSystemChoice()
			} else {
				m.moveSystemCursor(1)
			}
		case "h":
			if m.isSystemChoiceField() {
				m.cycleSystemChoice()
				return m, nil
			}
			m.editSystemFieldString("h")
		case "l":
			if m.isSystemChoiceField() {
				m.cycleSystemChoice()
				return m, nil
			}
			m.editSystemFieldString("l")
		case "enter":
			if m.isSystemChoiceField() {
				m.cycleSystemChoice()
				return m, nil
			}
			m.moveSystemField(1)
		case "ctrl+s":
			m.saveSystemDraft()
		case "backspace":
			m.editSystemFieldBackspace()
		case "delete":
			m.editSystemFieldDelete()
		case "home", "ctrl+a":
			m.systemCursor = 0
		case "end", "ctrl+e":
			m.systemCursor = len([]rune(m.systemFieldValue()))
		case "ctrl+u":
			if !m.isSystemChoiceField() {
				m.setSystemFieldValue("")
				m.systemCursor = 0
			}
		default:
			if len(msg.Runes) > 0 {
				m.editSystemFieldString(string(msg.Runes))
			}
		}
	case systemModeDelete:
		switch msg.String() {
		case "esc", "n", "q":
			m.systemMode = systemModeList
		case "y":
			m.deleteCurrentSystem()
		}
	}
	return m, nil
}

func (m *Model) openSystemsOverlay() {
	m.systems = config.NormalizeSystems(config.Settings{ActiveSystem: m.activeSystem, Systems: m.systems}).Systems
	m.activeSystem = config.NormalizeSystems(config.Settings{ActiveSystem: m.activeSystem, Systems: m.systems}).ActiveSystem
	m.overlay = overlaySystems
	m.systemMode = systemModeList
	m.systemsCursor = clamp(m.systemsCursor, 0, len(m.systems)-1)
}

func (m *Model) moveSystemsCursor(delta int) {
	if len(m.systems) == 0 {
		m.systemsCursor = 0
		return
	}
	m.systemsCursor = modIndex(m.systemsCursor+delta, len(m.systems))
}

func (m Model) currentSystem() config.System {
	systems := config.NormalizeSystems(config.Settings{ActiveSystem: m.activeSystem, Systems: m.systems}).Systems
	if len(systems) == 0 {
		return config.DefaultSystem()
	}
	return systems[clamp(m.systemsCursor, 0, len(systems)-1)]
}

func (m *Model) startAddSystem() {
	next := m.nextFreeRemoteNumber()
	m.systemDraft = config.System{
		ID:           fmt.Sprintf("remote-%d", next),
		Name:         fmt.Sprintf("remote %d", next),
		Kind:         "ssh",
		RemoteSocket: "/var/run/docker.sock",
		LocalSocket:  filepath.Join(os.TempDir(), fmt.Sprintf("whatthedock-remote-%d.sock", next)),
	}
	m.systemDraftNew = true
	m.systemDraftPassword = ""
	m.systemDraftHasStoredPassword = false
	m.systemField = systemFieldName
	m.systemCursor = len([]rune(m.systemDraft.Name))
	m.systemMode = systemModeEdit
}

// nextFreeRemoteNumber is the lowest N for which neither "remote-N" nor its
// tunnel socket belongs to an existing system. It can't be len(systems)+1:
// once a system has been deleted that lands on a number still in use, and two
// systems with one ID share a tunnel socket and a keychain entry — saving the
// second one's password would overwrite the first's.
func (m Model) nextFreeRemoteNumber() int {
	taken := map[string]bool{}
	for _, system := range m.systems {
		taken[system.ID] = true
		taken[system.LocalSocket] = true
	}
	for n := 1; ; n++ {
		id := fmt.Sprintf("remote-%d", n)
		socket := filepath.Join(os.TempDir(), fmt.Sprintf("whatthedock-remote-%d.sock", n))
		if !taken[id] && !taken[socket] {
			return n
		}
	}
}

func (m *Model) startEditSystem() {
	m.systemDraft = m.currentSystem()
	m.systemDraftNew = false
	m.systemDraftPassword = ""
	m.systemDraftHasStoredPassword = m.hasStoredPasswordFor(m.systemDraft)
	m.systemField = systemFieldName
	m.systemCursor = len([]rune(m.systemDraft.Name))
	m.systemMode = systemModeEdit
}

// hasStoredPasswordFor reports whether the OS keychain already has a
// password for system's ID — checked once, on entering edit mode or
// toggling into keychain auth, rather than on every render (a keychain
// lookup is a real D-Bus round trip on Linux, not free).
func (m Model) hasStoredPasswordFor(system config.System) bool {
	if system.Kind != "ssh" || system.SSHAuth != "keychain" || m.passwordFor == nil {
		return false
	}
	_, err := m.passwordFor(system.ID)
	return err == nil
}

func (m *Model) moveSystemField(delta int) {
	fields := m.visibleSystemFields()
	if len(fields) == 0 {
		m.systemField = systemFieldName
		m.systemCursor = 0
		return
	}
	current := 0
	for i, field := range fields {
		if field == m.systemField {
			current = i
			break
		}
	}
	m.systemField = fields[modIndex(current+delta, len(fields))]
	m.systemCursor = len([]rune(m.systemFieldValue()))
}

func (m Model) visibleSystemFields() []systemField {
	fields := []systemField{systemFieldName, systemFieldKind}
	if m.systemDraft.Kind == "ssh" {
		fields = append(fields, systemFieldSSHHost, systemFieldSSHUser, systemFieldSSHPort, systemFieldSSHAuth)
		if m.systemDraft.SSHAuth == "keychain" {
			fields = append(fields, systemFieldSSHPassword)
		}
		return append(fields, systemFieldRemoteSocket, systemFieldLocalSocket)
	}
	return append(fields, systemFieldDockerHost)
}

func (m Model) isSystemChoiceField() bool {
	return m.systemField == systemFieldKind || m.systemField == systemFieldSSHAuth
}

func (m *Model) cycleSystemChoice() {
	switch m.systemField {
	case systemFieldKind:
		m.toggleSystemKind()
	case systemFieldSSHAuth:
		m.toggleSystemAuth()
	}
}

func (m *Model) toggleSystemKind() {
	if m.systemDraft.Kind == "ssh" {
		m.systemDraft.Kind = "local"
		m.systemDraft.SSHAuth = ""
		return
	}
	m.systemDraft.Kind = "ssh"
	if m.systemDraft.SSHAuth == "" {
		m.systemDraft.SSHAuth = "config"
	}
	if m.systemDraft.RemoteSocket == "" {
		m.systemDraft.RemoteSocket = "/var/run/docker.sock"
	}
	if m.systemDraft.LocalSocket == "" {
		id := m.systemDraft.ID
		if id == "" {
			id = "remote"
		}
		m.systemDraft.LocalSocket = filepath.Join(os.TempDir(), "whatthedock-"+id+".sock")
	}
}

// toggleSystemAuth cycles config -> keychain -> password -> config. A
// blank SSHAuth (a system.Kind just switched to "ssh" this edit, before
// NormalizeSystems would default it) counts as "config" for this cycle —
// otherwise the very first press on a brand new system would only
// normalize the blank value instead of actually advancing it.
func (m *Model) toggleSystemAuth() {
	if m.systemDraft.Kind != "ssh" {
		return
	}
	switch m.systemDraft.SSHAuth {
	case "config", "":
		m.systemDraft.SSHAuth = "keychain"
	case "keychain":
		m.systemDraft.SSHAuth = "password"
	default: // "password"
		m.systemDraft.SSHAuth = "config"
	}
	m.systemDraftPassword = ""
	m.systemDraftHasStoredPassword = m.hasStoredPasswordFor(m.systemDraft)
}

func (m *Model) editSystemFieldBackspace() {
	value := m.systemFieldValue()
	runes := []rune(value)
	m.systemCursor = clamp(m.systemCursor, 0, len(runes))
	if m.systemCursor == 0 {
		return
	}
	runes = append(runes[:m.systemCursor-1], runes[m.systemCursor:]...)
	m.systemCursor--
	m.setSystemFieldValue(string(runes))
}

func (m *Model) editSystemFieldDelete() {
	if m.isSystemChoiceField() {
		return
	}
	runes := []rune(m.systemFieldValue())
	m.systemCursor = clamp(m.systemCursor, 0, len(runes))
	if m.systemCursor >= len(runes) {
		return
	}
	runes = append(runes[:m.systemCursor], runes[m.systemCursor+1:]...)
	m.setSystemFieldValue(string(runes))
}

func (m *Model) editSystemFieldString(value string) {
	if m.isSystemChoiceField() {
		return
	}
	runes := []rune(m.systemFieldValue())
	insert := []rune(value)
	m.systemCursor = clamp(m.systemCursor, 0, len(runes))
	updated := append([]rune{}, runes[:m.systemCursor]...)
	updated = append(updated, insert...)
	updated = append(updated, runes[m.systemCursor:]...)
	m.systemCursor += len(insert)
	m.setSystemFieldValue(string(updated))
}

func (m *Model) moveSystemCursor(delta int) {
	if m.isSystemChoiceField() {
		return
	}
	m.systemCursor = clamp(m.systemCursor+delta, 0, len([]rune(m.systemFieldValue())))
}

func (m Model) systemFieldValue() string {
	switch m.systemField {
	case systemFieldName:
		return m.systemDraft.Name
	case systemFieldDockerHost:
		return m.systemDraft.DockerHost
	case systemFieldSSHHost:
		return m.systemDraft.SSHHost
	case systemFieldSSHUser:
		return m.systemDraft.SSHUser
	case systemFieldSSHPort:
		return m.systemDraft.SSHPort
	case systemFieldSSHAuth:
		return systemAuthLabel(m.systemDraft.SSHAuth)
	case systemFieldSSHPassword:
		return m.systemDraftPassword
	case systemFieldRemoteSocket:
		return m.systemDraft.RemoteSocket
	case systemFieldLocalSocket:
		return m.systemDraft.LocalSocket
	default:
		return m.systemDraft.Kind
	}
}

// systemFieldValueWithCaret mirrors settingsEditValueWithCaret's caret
// convention — masked as bullets for systemFieldSSHPassword (a real
// password field being actively typed, not just masked when idle).
func (m Model) systemFieldValueWithCaret() string {
	runes := []rune(m.systemFieldValue())
	if m.systemField == systemFieldSSHPassword {
		runes = []rune(strings.Repeat("•", len(runes)))
	}
	cursor := clamp(m.systemCursor, 0, len(runes))
	withCaret := append([]rune{}, runes[:cursor]...)
	withCaret = append(withCaret, '|')
	withCaret = append(withCaret, runes[cursor:]...)
	return string(withCaret)
}

func (m *Model) setSystemFieldValue(value string) {
	switch m.systemField {
	case systemFieldName:
		m.systemDraft.Name = value
	case systemFieldDockerHost:
		m.systemDraft.DockerHost = value
	case systemFieldSSHHost:
		m.systemDraft.SSHHost = value
	case systemFieldSSHUser:
		m.systemDraft.SSHUser = value
	case systemFieldSSHPort:
		m.systemDraft.SSHPort = value
	case systemFieldSSHPassword:
		m.systemDraftPassword = value
	case systemFieldRemoteSocket:
		m.systemDraft.RemoteSocket = value
	case systemFieldLocalSocket:
		m.systemDraft.LocalSocket = value
	}
}

func (m *Model) saveSystemDraft() {
	m.systemDraft = config.NormalizeSystems(config.Settings{ActiveSystem: m.systemDraft.ID, Systems: []config.System{m.systemDraft}}).Systems[0]
	if err := validateSystem(m.systemDraft); err != nil {
		m.status, m.statusErr = "system: "+err.Error(), true
		return
	}
	if m.systemDraftNew {
		// Checked before anything is written to the keychain: a duplicate ID
		// would store this password over the other system's.
		for _, existing := range m.systems {
			if existing.ID == m.systemDraft.ID {
				m.status, m.statusErr = fmt.Sprintf("system: id %q is already used by %q", existing.ID, existing.Name), true
				return
			}
		}
	}
	// A blank password field on an existing keychain-mode entry means
	// "leave the already-stored password alone," not "clear it" — only a
	// non-empty retype writes anything. A store failure (no keychain
	// backend available, etc.) aborts the save rather than silently
	// persisting a system that can never actually connect.
	if m.systemDraft.SSHAuth == "keychain" && m.systemDraftPassword != "" && m.storePassword != nil {
		if err := m.storePassword(m.systemDraft.ID, m.systemDraftPassword); err != nil {
			m.status, m.statusErr = "system: "+err.Error(), true
			return
		}
		m.systemDraftPassword = ""
	}
	if m.systemDraftNew {
		m.systems = append(m.systems, m.systemDraft)
		m.systemsCursor = len(m.systems) - 1
	} else {
		index := clamp(m.systemsCursor, 0, len(m.systems)-1)
		previous, draft := m.systems[index], m.systemDraft
		if previous.Kind == "ssh" && draft.Kind == "ssh" && draft.LocalSocket == previous.LocalSocket &&
			(systems.SSHTarget(draft) != systems.SSHTarget(previous) || draft.SSHPort != previous.SSHPort || draft.RemoteSocket != previous.RemoteSocket) {
			// The previous forward can outlive the UI. Keep a changed
			// endpoint from adopting a live socket owned by that forward.
			m.systemDraft.LocalSocket = filepath.Join(os.TempDir(), fmt.Sprintf("whatthedock-%s-%x.sock", safeComposeFilename(draft.ID), time.Now().UnixNano()))
		}
		if previous.Kind == "ssh" && previous.SSHAuth == "keychain" && m.forgetPassword != nil &&
			(draft.Kind != "ssh" || draft.SSHAuth != "keychain") {
			// No longer a keychain system: drop its stored password rather
			// than leave a secret nothing will ever use (or that a later
			// system with the same ID would silently pick up).
			_ = m.forgetPassword(previous.ID)
		}
		m.systems[index] = m.systemDraft
	}
	m.systemMode = systemModeList
	m.saveSettings()
}

func (m *Model) deleteCurrentSystem() {
	if len(m.systems) <= 1 {
		m.systemMode = systemModeList
		return
	}
	index := clamp(m.systemsCursor, 0, len(m.systems)-1)
	deleted := m.systems[index]
	if deleted.ID == m.activeSystem {
		m.systemMode = systemModeList
		m.status, m.statusErr = "switch systems before deleting the active system", true
		return
	}
	if deleted.Kind == "ssh" && m.forgetPassword != nil {
		_ = m.forgetPassword(deleted.ID) // best-effort: no orphaned secret left behind, but a deleted system shouldn't fail to delete over it
	}
	m.systems = append(m.systems[:index], m.systems[index+1:]...)
	m.systemsCursor = clamp(index, 0, len(m.systems)-1)
	m.systemMode = systemModeList
	m.saveSettings()
}

func (m Model) switchSystemCmd(system config.System) tea.Cmd {
	if m.activeSystemConfig().Kind == "demo" {
		return func() tea.Msg {
			return systemSwitchMsg{err: errors.New("system switching is unavailable in demo mode")}
		}
	}
	if system.ID == "" || (system == m.connectedSystem && system.SSHAuth != "password") {
		return nil
	}
	if m.providerFor == nil {
		return func() tea.Msg {
			return systemSwitchMsg{system: system, err: errors.New("system switching is unavailable in this build")}
		}
	}
	if system.Kind == "ssh" && system.SSHAuth == "password" {
		cmd, err := systems.SSHCommand(system)
		if err != nil {
			return func() tea.Msg {
				return systemSwitchMsg{system: system, err: err}
			}
		}
		if cmd != nil {
			return tea.ExecProcess(cmd, func(err error) tea.Msg {
				return systemTunnelMsg{system: system, err: err}
			})
		}
	}
	return m.providerSwitchCmd(system)
}

func (m Model) testSystemCmd(system config.System) tea.Cmd {
	if m.activeSystemConfig().Kind == "demo" {
		return func() tea.Msg {
			return systemTestMsg{system: system, err: errors.New("system testing is unavailable in demo mode")}
		}
	}
	if m.providerFor == nil {
		return func() tea.Msg {
			return systemTestMsg{system: system, err: errors.New("system testing is unavailable in this build")}
		}
	}
	if system.Kind == "ssh" && system.SSHAuth == "password" {
		cmd, err := systems.SSHCommand(system)
		if err != nil {
			return func() tea.Msg {
				return systemTestMsg{system: system, err: err}
			}
		}
		if cmd != nil {
			return tea.ExecProcess(cmd, func(err error) tea.Msg {
				return systemTunnelMsg{system: system, test: true, err: err}
			})
		}
	}
	return m.providerTestCmd(system)
}

// execShellCommand builds the docker exec subprocess for dropping into a
// running container's shell. Prefers bash if present, falling back to sh,
// since most images have one or the other but rarely lack both. An empty
// DOCKER_HOST from systems.DockerHostFor means "use Docker's own default
// resolution" — leave the subprocess env untouched rather than overriding
// it with an empty value.
func execShellCommand(system config.System, id domain.ResourceID) *exec.Cmd {
	args := []string{"exec", "-it", id.ID, "sh", "-c", "[ -x /bin/bash ] && exec bash || exec sh"}
	host := systems.DockerHostFor(system)
	if host != "" {
		args = append([]string{"--host", host}, args...)
	}
	cmd := exec.Command("docker", args...)
	if host != "" {
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+host, "DOCKER_CONTEXT=")
	}
	return cmd
}

// execShellCmd hands the real terminal over to docker exec for an
// interactive session — the same tea.ExecProcess mechanism already used for
// the SSH password prompt (see switchSystemCmd), just for a foreground
// session the user directly controls instead of a backgrounded tunnel.
func (m Model) execShellCmd(selected domain.Container) tea.Cmd {
	if m.provider.Host().ID == "demo" {
		return func() tea.Msg {
			return execShellDoneMsg{name: selected.DisplayName(), err: errors.New("shell access is unavailable in demo mode")}
		}
	}
	cmd := execShellCommand(m.activeSystemConfig(), selected.ID)
	name := selected.DisplayName()
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return execShellDoneMsg{name: name, err: err}
	})
}

func (m Model) providerSwitchCmd(system config.System) tea.Cmd {
	factory := m.providerFor
	return func() tea.Msg {
		provider, err := factory(context.Background(), system)
		if err == nil && provider == nil {
			err = errors.New("system provider is unavailable")
		}
		return systemSwitchMsg{system: system, provider: provider, err: err}
	}
}

func (m Model) providerTestCmd(system config.System) tea.Cmd {
	factory := m.providerFor
	return func() tea.Msg {
		ctx := context.Background()
		provider, err := factory(ctx, system)
		if err != nil {
			return systemTestMsg{system: system, err: err}
		}
		if provider == nil {
			return systemTestMsg{system: system, err: errors.New("system provider is unavailable")}
		}
		defer provider.Close()
		return systemTestMsg{system: system, err: provider.Ping(ctx)}
	}
}

func validateSystem(system config.System) error {
	system = config.NormalizeSystems(config.Settings{ActiveSystem: system.ID, Systems: []config.System{system}}).Systems[0]
	if strings.TrimSpace(system.Name) == "" {
		return errors.New("name is required")
	}
	switch system.Kind {
	case "ssh":
		if strings.TrimSpace(system.SSHHost) == "" {
			return errors.New("ssh host is required")
		}
		if strings.TrimSpace(system.SSHPort) != "" {
			port, err := strconv.Atoi(system.SSHPort)
			if err != nil || port < 1 || port > 65535 {
				return errors.New("ssh port must be 1-65535")
			}
		}
		if strings.TrimSpace(system.RemoteSocket) == "" {
			return errors.New("remote socket is required")
		}
		if strings.TrimSpace(system.LocalSocket) == "" {
			return errors.New("local socket is required")
		}
	case "local", "":
	default:
		return fmt.Errorf("unknown system kind %q", system.Kind)
	}
	return nil
}

func systemSwitchStatus(system config.System) string {
	if system.Kind == "ssh" && system.SSHAuth == "password" {
		return "opening SSH password prompt for " + system.Name
	}
	return "switching system to " + system.Name
}

func systemTestStatus(system config.System) string {
	if system.Kind == "ssh" && system.SSHAuth == "password" {
		return "opening SSH password prompt to test " + system.Name
	}
	return "testing system " + system.Name
}

func systemAuthLabel(auth string) string {
	switch auth {
	case "password":
		return "password prompt"
	case "keychain":
		return "keychain"
	default:
		return "config/agent"
	}
}

func (m *Model) resetDockerState() {
	m.deleteContainer, m.deleteProject, m.deleteFiles = nil, "", nil
	m.loading = true
	m.snapshot = domain.Snapshot{}
	m.rows = nil
	m.cursor = 0
	m.focusedTreeKey = treeRowKey{}
	m.problemCursor = 0
	m.selectedID = domain.ResourceID{}
	m.selected = nil
	m.inspectorScroll = 0
	m.inspectorCursor = 0
	m.logLines = nil
	m.stackLogs = ""
	m.logViewID = domain.ResourceID{}
	m.logChan = nil
	m.logCancel = nil
	m.logErr = nil
	m.logLoading = false
	m.logReplaceOnDrain = false
	m.stats = nil
	m.statsID = domain.ResourceID{}
	m.statsHistory = map[domain.ResourceID]statsHistory{}
	m.statsLoading = false
	m.statsErr = nil
	m.eventChan = nil
	m.eventCancel = nil
	m.snapshotDirty = false
	m.eventBackoff = 0
}

func (m Model) handleCommandPaletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.filteredCommands()
	last := max(0, len(items)-1)
	switch msg.String() {
	case "esc":
		m.overlay = overlayNone
	case "up", "shift+tab":
		m.commandCursor = clamp(m.commandCursor-1, 0, last)
	case "down", "tab":
		m.commandCursor = clamp(m.commandCursor+1, 0, last)
	case "pgup":
		m.commandCursor = clamp(m.commandCursor-m.commandListRows(), 0, last)
	case "pgdown":
		m.commandCursor = clamp(m.commandCursor+m.commandListRows(), 0, last)
	case "home":
		m.commandCursor = 0
	case "end":
		m.commandCursor = last
	case "enter":
		if len(items) == 0 {
			return m, nil
		}
		item := items[clamp(m.commandCursor, 0, last)]
		if !item.Enabled {
			return m, nil
		}
		m.overlay = overlayNone
		return m.executeCommand(item.ID)
	case "backspace":
		m.commandFilter = dropLastRune(m.commandFilter)
		m.commandCursor = 0
	case "ctrl+u":
		m.commandFilter = ""
		m.commandCursor = 0
	default:
		if len(msg.Runes) > 0 {
			m.commandFilter += string(msg.Runes)
			m.commandCursor = 0
		}
	}
	return m, nil
}

func dropLastRune(value string) string {
	_, size := utf8.DecodeLastRuneInString(value)
	return value[:len(value)-size]
}

func (m Model) executeCommand(id actions.ID) (tea.Model, tea.Cmd) {
	switch id {
	case actions.Refresh:
		return m, m.refreshCmd()
	case actions.Create:
		return m, m.openCreateOverlay()
	case actions.Edit:
		return m.openEditSelection()
	case actions.ShowDashboard:
		return m.openDashboardOverlay()
	case actions.StartStop:
		return m, m.actionCmd(actions.StartStop, m.startStopLabel())
	case actions.Restart:
		return m, m.actionCmd(actions.Restart, "restart")
	case actions.Pause:
		return m, m.actionCmd(actions.Pause, m.pauseLabel())
	case actions.Kill:
		return m, m.actionCmd(actions.Kill, "kill")
	case actions.Delete:
		if m.selectedContainer() != nil {
			m.captureDeleteTarget()
			m.openDeleteForSelectedContainer()
		}
	case actions.Replicate:
		if selected := m.selectedContainer(); selected != nil {
			m.overlay = overlayReplicate
		}
	case actions.RestoreBackup:
		return m.openRestoreComposeConfirm()
	case actions.Clone:
		if selected := m.selectedContainer(); selected != nil {
			m.openCloneOverlay()
		}
	case actions.Yank:
		if selected := m.selectedContainer(); selected != nil {
			return m, m.yankSelectedCmd(selected.ID)
		}
	case actions.Paste:
		return m, m.preparePastePlanCmd()
	case actions.CurateImages:
		return m.openImageCuration()
	case actions.CurateNetworks:
		return m.openNetworkCuration()
	case actions.CurateVolumes:
		return m.openVolumeCuration()
	case actions.CurateCompose:
		return m.openComposeCuration()
	case actions.ExecShell:
		if selected := m.selectedContainer(); selected != nil && selected.IsRunning() {
			return m, m.execShellCmd(*selected)
		}
	case actions.FocusLogs:
		return m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	case actions.ShowProblems:
		m.focus = paneActivity
		m.mode = activityProblems
		m.syncProblemCursor()
	case actions.ShowActivity:
		return m.openActivityLog()
	case actions.ShowTemplates:
		return m.openTemplates()
	case actions.ShowStats:
		m.focus = paneActivity
		m.mode = activityStats
		if selected := m.selectedContainer(); selected != nil {
			m.selectedID = selected.ID
			m.statsLoading = true
			m.statsErr = nil
			return m, m.loadStatsCmd(selected.ID)
		}
	case actions.OpenCopy:
		m.openCopyOverlay()
	case actions.OpenPort:
		m.openOpenOverlayFor(openKindPort)
	case actions.OpenMount:
		m.openOpenOverlayFor(openKindMount)
	case actions.OpenFilter:
		m.openTreeFilter()
	case actions.OpenLogFilter:
		m.focus = paneActivity
		m.mode = activityLogs
		if row := m.currentRow(); row != nil && row.kind == rowProject && m.stackLogs != row.project {
			cmd := m.openStackLogs(row.project)
			m.openLogFilter()
			return m, cmd
		}
		m.openLogFilter()
		if m.selected != nil && m.logChan == nil && len(m.logLines) == 0 {
			return m, m.startLogsCmd(m.selected.ID)
		}
	case actions.OpenHelp:
		m.openHelp()
	case actions.OpenAbout:
		return m.openAboutOverlay()
	case actions.OpenTheme:
		m.openThemePicker()
	case actions.OpenSettings:
		m.openSettingsOverlay()
	case actions.OpenSystems:
		m.openSystemsOverlay()
	case actions.CommandPalette:
		m.overlay = overlayCommandPalette
		m.commandFilter = ""
		m.commandCursor = 0
	case actions.ShutdownHost:
		return m.openHostPowerConfirm(hostPowerShutdown)
	case actions.RebootHost:
		return m.openHostPowerConfirm(hostPowerReboot)
	case actions.Quit:
		m.cleanup()
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) openAboutOverlay() (tea.Model, tea.Cmd) {
	m.overlay = overlayAbout
	m.aboutFromSettings = false // only Settings > About sets this, after opening
	m.aboutFrame = 0
	m.aboutSpotlights = newAboutSpotlights(aboutSpotlightCount, len(aboutLogo()), aboutContentWidth(m.width))
	return m, tickAbout()
}

// openDashboardOverlay opens the full-screen fleet dashboard and kicks off
// its own stats-polling loop immediately (see dashboardRefreshCmd) rather
// than waiting a full StatsRefresh interval for the first paint — same
// load-on-entry shape as opening the single-container Stats pane.
func (m Model) openDashboardOverlay() (tea.Model, tea.Cmd) {
	m.overlay = overlayDashboard
	m.dashboardCursor = 0
	m.dashboardCursorID = domain.ResourceID{}
	m.dashboardCursorActive = false
	m.dashboardRefreshFrame = m.statusPulseFrame
	return m, m.dashboardRefreshCmd()
}

func (m *Model) openThemePicker() {
	// Resolve when opening, so previewing Omarchy after a desktop switch
	// cannot select the palette captured when this app started.
	m.themes = tideui.NewThemePicker(tideui.ThemePickerOptions{
		Themes: pickableThemes(), InitialTheme: m.theme.Name, Title: "THEMES",
	})
	m.themes.Open(m.theme.Name)
	m.overlay = overlayThemePicker
}

func (m *Model) openSettingsOverlay() {
	m.settingsDraft = m.settings
	m.overlay = overlaySettings
	m.settingsCursor = m.firstSettingsRow()
	m.settingsPaneFocus = false
}

func (m *Model) openCopyOverlay() {
	if m.selectedContainer() == nil {
		m.status, m.statusErr = "no container selected", true
		return
	}
	m.overlay = overlayCopy
	m.copyCursor = clamp(m.copyCursor, 0, len(m.copyRows())-1)
}

func (m *Model) openOpenOverlay() {
	if m.selectedContainer() == nil {
		m.status, m.statusErr = "no container selected", true
		return
	}
	rows := m.openRows()
	if len(rows) == 0 {
		m.status, m.statusErr = "nothing openable for selected container", true
		return
	}
	m.overlay = overlayOpen
	m.openCursor = clamp(m.openCursor, 0, len(rows)-1)
}

func (m *Model) openOpenOverlayFor(kind openKind) {
	m.openOpenOverlay()
	if m.overlay != overlayOpen {
		return
	}
	for i, row := range m.openRows() {
		if row.kind == kind {
			m.openCursor = i
			return
		}
	}
}

func (m Model) copyRows() []copyRow {
	ctr := m.selectedContainer()
	if ctr == nil {
		return nil
	}
	var rows []copyRow
	add := func(label, value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			rows = append(rows, copyRow{label: label, value: value})
		}
	}

	// AI analysis only shows up here once it actually belongs to ctr — the
	// same aiAnalysisFor guard problemInsightText uses, so opening Copy
	// right after Enter-selecting the problem row you just ran "a" on (the
	// normal way to act on a highlighted problem with any general
	// container action, same as l/g/D/etc.) surfaces it, but Copy on some
	// other container never shows a mismatched result under the wrong one.
	if m.aiAnalysisFor == ctr.ID {
		add("AI analysis", m.aiAnalysis)
	}

	add("Container ID", ctr.ID.ID)
	add("Name", ctr.DisplayName())
	add("Image", ctr.Image)
	add("Image ID", ctr.ImageID)
	add("Compose stack", ctr.Compose.Project)
	add("Compose service", ctr.Compose.Service)
	add("Compose number", ctr.Compose.ContainerNumber)
	add("Compose config", ctr.Compose.ConfigFiles)
	for _, port := range ctr.Ports {
		add("Port", copyPortValue(port))
	}
	for _, mount := range ctr.Mounts {
		add("Mount", copyMountValue(mount))
	}
	keys := make([]string, 0, len(ctr.Labels))
	for key := range ctr.Labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		add("Label "+key, key+"="+ctr.Labels[key])
	}
	return rows
}

func (m *Model) moveCopyCursor(delta int) {
	rows := m.copyRows()
	if len(rows) == 0 {
		m.copyCursor = 0
		return
	}
	m.copyCursor = (m.copyCursor + delta + len(rows)) % len(rows)
}

func copyPortValue(port domain.Port) string {
	private := fmt.Sprintf("%d/%s", port.Private, port.Type)
	if port.Public <= 0 {
		return private
	}
	public := fmt.Sprintf("%d", port.Public)
	if strings.TrimSpace(port.IP) != "" {
		public = port.IP + ":" + public
	}
	return public + " -> " + private
}

func copyMountValue(mount domain.Mount) string {
	value := mount.Source + " -> " + mount.Destination
	var meta []string
	if mount.Type != "" {
		meta = append(meta, mount.Type)
	}
	if mount.Mode != "" {
		meta = append(meta, mount.Mode)
	}
	if !mount.ReadWrite {
		meta = append(meta, "ro")
	}
	if len(meta) > 0 {
		value += " (" + strings.Join(meta, ", ") + ")"
	}
	return value
}

func copyTextCmd(value string) tea.Cmd {
	sequence := osc52.New(value).String()
	return func() tea.Msg {
		_, _ = io.WriteString(clipboardWriter, sequence)
		return nil
	}
}

func (m Model) openRows() []openRow {
	ctr := m.selectedContainer()
	if ctr == nil {
		return nil
	}
	var rows []openRow
	for _, port := range ctr.Ports {
		target := portOpenTarget(port)
		if target == "" {
			continue
		}
		rows = append(rows, openRow{kind: openKindPort, label: "Port", value: copyPortValue(port), target: target})
	}
	for _, mount := range ctr.Mounts {
		target := strings.TrimSpace(mount.Source)
		if target == "" {
			target = strings.TrimSpace(mount.Destination)
		}
		if target != "" {
			rows = append(rows, openRow{kind: openKindMount, label: "Mount", value: copyMountValue(mount), target: target})
		}
	}
	for _, path := range splitComposeConfigFiles(ctr.Compose.ConfigFiles) {
		rows = append(rows, openRow{kind: openKindMount, label: "Compose config", value: path, target: path})
	}
	return rows
}

func (m *Model) moveOpenCursor(delta int) {
	rows := m.openRows()
	if len(rows) == 0 {
		m.openCursor = 0
		return
	}
	m.openCursor = (m.openCursor + delta + len(rows)) % len(rows)
}

func portOpenTarget(port domain.Port) string {
	if port.Public <= 0 {
		return ""
	}
	host := strings.TrimSpace(port.IP)
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "localhost"
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, port.Public)
}

func splitComposeConfigFiles(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func openTargetCmd(label, target string) tea.Cmd {
	return func() tea.Msg {
		if err := openTarget(target); err != nil {
			return openDoneMsg{label: strings.ToLower(label), err: err}
		}
		return openDoneMsg{label: strings.ToLower(label)}
	}
}

func defaultOpenTarget(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func (m Model) settingsRows() []settingsRow {
	settings := m.settingsForRows()
	rows := []settingsRow{
		{label: "Stats", kind: settingsRowSection},
		{label: "Graph style", value: settings.GraphStyle.String()},
		{label: "Graph color", value: settings.GraphColor.String()},
		{label: "Show deltas", value: onOff(settings.ShowDeltas)},
		{label: "Stats refresh", value: formatRefreshInterval(settings.StatsRefresh)},
		{label: "Logs", kind: settingsRowSection},
		{label: "Log color", value: settings.LogColor.String()},
		{label: "Log health color", value: onOff(settings.LogHealthColor)},
		{label: "Behavior", kind: settingsRowSection},
		{label: "Default pane", value: activityModeName(settings.DefaultActivity)},
		{label: "Start in dashboard", value: onOff(settings.StartInDashboard)},
		{label: "Modal shadow", value: onOff(settings.ModalShadow)},
		{label: "Editor", kind: settingsRowSection},
		{label: "Vim mode", value: onOff(settings.CreateVim)},
		{label: "AI", kind: settingsRowSection},
		{label: "AI provider", value: settings.AIProvider.String()},
		{label: "AI model", value: emptyAs(short(settings.AIModel, 30), "(provider default)"), kind: settingsRowText},
		{label: "AI API key", value: maskedSecret(settings.AIAPIKey), kind: settingsRowSecretText},
	}
	if settings.AIProvider == aiProviderCustom {
		rows = append(rows, settingsRow{label: "AI base URL", value: emptyAs(short(settings.AIBaseURL, 30), "(not set)"), kind: settingsRowText})
	}
	rows = append(rows,
		settingsRow{label: "Diagnostics", kind: settingsRowSection},
		settingsRow{label: "App log", value: settings.AppLog.String()},
		settingsRow{label: "View app log", value: "view", kind: settingsRowAction, action: settingsActionViewAppLog},
		settingsRow{label: "About", kind: settingsRowSection},
		settingsRow{label: "About WhatTheDock", value: "view", kind: settingsRowAction, action: settingsActionOpenAbout},
		settingsRow{label: "View changelog", value: "view", kind: settingsRowAction, action: settingsActionViewChangelog},
		settingsRow{label: "Maintenance", kind: settingsRowSection},
		settingsRow{label: "Reset defaults", value: "apply", kind: settingsRowAction, action: settingsActionResetDefaults},
		settingsRow{label: "Check for update", value: m.updateCheckRowValue(), kind: settingsRowAction, action: settingsActionCheckUpdate},
	)
	return rows
}

// maskedSecret is the "AI API key" row's display value outside of active
// editing — a fixed-length mask regardless of the real key's length, so
// the settings overlay never leaks even how long the stored key is.
func maskedSecret(value string) string {
	if strings.TrimSpace(value) == "" {
		return "(not set)"
	}
	return strings.Repeat("•", 8)
}

// systemPasswordFieldDisplay is the keychain-mode password row's idle
// value: masked bullets for a freshly typed, not-yet-saved password;
// "(stored)" for an existing entry the user just hasn't retyped (see
// systemDraftHasStoredPassword's doc comment — showing "(not set)" here
// would wrongly suggest nothing is saved); "(not set)" otherwise.
func (m Model) systemPasswordFieldDisplay() string {
	if m.systemDraftPassword != "" {
		return maskedSecret(m.systemDraftPassword)
	}
	if m.systemDraftHasStoredPassword {
		return "(stored)"
	}
	return "(not set)"
}

// updateCheckRowValue is the "Check for update" settings row's right-hand
// value — reflects whatever the most recent check (automatic or manual)
// found, or "check" as the idle prompt before any check has run this
// session.
func (m Model) updateCheckRowValue() string {
	switch {
	case m.updateChecking:
		return "checking…"
	case m.updateCheckErr != nil:
		return "check failed"
	case m.updateAvailableVersion != "":
		return m.updateAvailableVersion + " available"
	case !m.updateLastCheck.IsZero():
		return "up to date"
	default:
		return "check"
	}
}

func (m Model) settingsForRows() appSettings {
	if m.overlay == overlaySettings {
		return m.settingsDraft
	}
	return m.settings
}

// settingsSection is one sidebar entry: a section heading and the half-open
// range [start, end) of its selectable rows in settingsRows().
type settingsSection struct {
	title      string
	start, end int
}

func settingsSections(rows []settingsRow) []settingsSection {
	var sections []settingsSection
	for i, row := range rows {
		switch {
		case row.kind == settingsRowSection:
			sections = append(sections, settingsSection{title: row.label, start: i + 1, end: i + 1})
		case len(sections) > 0:
			sections[len(sections)-1].end = i + 1
		}
	}
	return sections
}

// settingsSectionIndex is the section containing cursor, or 0.
func settingsSectionIndex(sections []settingsSection, cursor int) int {
	for i, s := range sections {
		if cursor >= s.start && cursor < s.end {
			return i
		}
	}
	return 0
}

// moveSettingsCursor moves within the active section, wrapping at its ends.
func (m *Model) moveSettingsCursor(delta int) {
	sections := settingsSections(m.settingsRows())
	if len(sections) == 0 {
		m.settingsCursor = 0
		return
	}
	s := sections[settingsSectionIndex(sections, m.settingsCursor)]
	m.settingsCursor = s.start + modIndex(m.settingsCursor-s.start+delta, s.end-s.start)
}

// moveSettingsSection jumps to the first row of the previous/next section.
func (m *Model) moveSettingsSection(delta int) {
	sections := settingsSections(m.settingsRows())
	if len(sections) == 0 {
		return
	}
	m.settingsCursor = sections[modIndex(settingsSectionIndex(sections, m.settingsCursor)+delta, len(sections))].start
}

func (m Model) firstSettingsRow() int {
	for i, row := range m.settingsRows() {
		if row.kind != settingsRowSection {
			return i
		}
	}
	return 0
}

// cycleDashboardGraphStyle lets the Dashboard overlay's left/right keys
// change Graph style directly, without a trip through the Settings
// screen. Unlike cycleSetting (which stages changes in m.settingsDraft
// until the user hits ctrl+s), this mutates the live m.settings and
// persists immediately — the Dashboard has no draft/staging concept of
// its own, and openSettingsOverlay always re-copies m.settingsDraft from
// m.settings on open, so a later Settings-screen visit picks this up
// automatically. Mirrors the theme picker's own confirm path (see
// overlayThemePicker's case in handleOverlayKey) for that same
// change-live-setting-and-persist-immediately shape.
func (m *Model) cycleDashboardGraphStyle(direction int) {
	m.settings.GraphStyle = graphStyle(modIndex(int(m.settings.GraphStyle)+direction, 5))
	m.saveSettings()
	m.status, m.statusErr = "graph style: "+m.settings.GraphStyle.String(), false
}

func (m *Model) cycleSetting(index, direction int) {
	if direction == 0 {
		direction = 1
	}
	rows := m.settingsRows()
	if len(rows) == 0 {
		return
	}
	row := rows[clamp(index, 0, len(rows)-1)]
	if row.kind == settingsRowSection {
		return
	}
	if row.action == settingsActionResetDefaults {
		m.settingsDraft = defaultSettings()
		m.settingsCursor = clamp(index, 0, len(m.settingsRows())-1)
		m.status, m.statusErr = "settings reset staged", false
		return
	}
	switch row.label {
	case "Graph style":
		m.settingsDraft.GraphStyle = graphStyle(modIndex(int(m.settingsDraft.GraphStyle)+direction, 5))
	case "Graph color":
		m.settingsDraft.GraphColor = graphColorMode(modIndex(int(m.settingsDraft.GraphColor)+direction, 3))
	case "Log color":
		m.settingsDraft.LogColor = logColorMode(modIndex(int(m.settingsDraft.LogColor)+direction, 4))
	case "Log health color":
		m.settingsDraft.LogHealthColor = !m.settingsDraft.LogHealthColor
	case "Show deltas":
		m.settingsDraft.ShowDeltas = !m.settingsDraft.ShowDeltas
	case "Stats refresh":
		intervals := []time.Duration{time.Second, 2 * time.Second, 5 * time.Second}
		current := 1
		for i, interval := range intervals {
			if m.settingsDraft.StatsRefresh == interval {
				current = i
				break
			}
		}
		m.settingsDraft.StatsRefresh = intervals[modIndex(current+direction, len(intervals))]
	case "Default pane":
		m.settingsDraft.DefaultActivity = activityMode(modIndex(int(m.settingsDraft.DefaultActivity)+direction, 3))
	case "Start in dashboard":
		m.settingsDraft.StartInDashboard = !m.settingsDraft.StartInDashboard
	case "Modal shadow":
		m.settingsDraft.ModalShadow = !m.settingsDraft.ModalShadow
	case "Vim mode":
		m.settingsDraft.CreateVim = !m.settingsDraft.CreateVim
	case "App log":
		m.settingsDraft.AppLog = appLogMode(modIndex(int(m.settingsDraft.AppLog)+direction, 3))
	case "AI provider":
		m.settingsDraft.AIProvider = aiProvider(modIndex(int(m.settingsDraft.AIProvider)+direction, 4))
	}
}

func (m *Model) saveSettingsDraft() {
	m.settings = m.settingsDraft
	setEditorVimMode(m.settings.CreateVim)
	m.saveSettings()
}

// appLogMaxLines caps the in-memory buffer so a long session doesn't grow
// it unbounded — oldest lines drop off first, same trim shape as other
// ring buffers in this codebase (e.g. stats history).
const appLogMaxLines = 500

// recordAppLog appends a line to the app log when the status bar just
// changed to a new, non-empty message — called once per Update from the
// wrapper above with the *previous* status/statusErr, so it only fires on
// an actual transition, not every tick the same status is held.
//
// Error status lines are captured in memory unconditionally, even with
// AppLog off — you don't know you'll want the log until after the error
// you're chasing has already happened, so gating errors behind an opt-in
// setting would defeat the point. off/on/save instead control the routine
// info-level noise (only kept once turned on) and disk persistence (save
// only) — see appLogMode.
func (m *Model) recordAppLog(prevStatus string, prevErr bool) {
	if m.status == "" || (m.status == prevStatus && m.statusErr == prevErr) {
		return
	}
	if !m.statusErr && m.settings.AppLog == appLogOff {
		return
	}
	level := "INFO"
	if m.statusErr {
		level = "ERROR"
	}
	// A failed docker/compose command's raw combined output (the common
	// source of an error status) is often several lines, not one — a port
	// conflict plus the compose CLI's own surrounding context, for
	// example. The app-log overlay (renderOverlay's overlayAppLog case)
	// budgets and scrolls by *entries* on the assumption that one entry
	// renders as exactly one row; a single entry with embedded newlines
	// breaks that assumption and can push real rows silently off the
	// bottom of the overlay the same way an unbounded preview did
	// upstream of this. Splitting here instead keeps every entry genuinely
	// one row, so the existing budget/scroll math keeps working without
	// needing to special-case multi-line content at render time.
	prefix := fmt.Sprintf("%s  %-5s  ", time.Now().Format("15:04:05"), level)
	statusLines := strings.Split(strings.TrimRight(m.status, "\n"), "\n")
	newLines := make([]string, 0, len(statusLines))
	for i, text := range statusLines {
		if i == 0 {
			newLines = append(newLines, prefix+text)
		} else {
			newLines = append(newLines, strings.Repeat(" ", len(prefix))+text)
		}
	}
	m.appLogLines = append(m.appLogLines, newLines...)
	if len(m.appLogLines) > appLogMaxLines {
		m.appLogLines = m.appLogLines[len(m.appLogLines)-appLogMaxLines:]
	}
	if m.settings.AppLog == appLogSave {
		for _, line := range newLines {
			m.writeAppLogLine(line)
		}
	}
}

// writeAppLogLine appends one line to the on-disk app log, opening the file
// (once, lazily) the first time save mode actually has something to write.
// A failure to open it is silent rather than surfaced as a status error —
// logging a logging failure would just be noise, and the in-memory buffer
// (still populated regardless of save mode) remains available either way.
func (m *Model) writeAppLogLine(line string) {
	if m.appLogFile == nil {
		path := m.appLogFilePath()
		if path == "" {
			return
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		// The app log can carry error text; keep it owner-only, and tighten
		// a log left behind at the old 0644 by an earlier version.
		_ = f.Chmod(0o600)
		m.appLogFile = f
	}
	fmt.Fprintln(m.appLogFile, line)
}

// appLogFilePath is whatthedock.log next to settings.json — same directory
// as everything else this app persists, rather than introducing a new
// config location just for this.
func (m Model) appLogFilePath() string {
	if m.settingsPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(m.settingsPath), "whatthedock.log")
}

func (m *Model) saveSettings() {
	if !m.saveSettingsQuietly() {
		return
	}
	if m.status == "settings reset to defaults" && !m.statusErr {
		return
	}
	m.status, m.statusErr = "settings saved", false
}

// saveSettingsQuietly persists settings without announcing success, for saves
// the user didn't ask for (e.g. the background update check) that must not
// overwrite whatever the status bar is showing. It reports whether the write
// succeeded; a failure is still surfaced.
func (m *Model) saveSettingsQuietly() bool {
	if m.settingsPath == "" {
		return false
	}
	if err := config.SaveSettings(m.settingsPath, m.persistedSettings()); err != nil {
		m.status, m.statusErr = "settings: "+err.Error(), true
		return false
	}
	return true
}

func (s graphStyle) String() string {
	switch s {
	case graphStyleBlocks:
		return "blocks"
	case graphStyleBraille:
		return "braille"
	case graphStyleBars:
		return "bars"
	case graphStyleGauge:
		return "gauge"
	default:
		return "wave"
	}
}

func (m graphColorMode) String() string {
	switch m {
	case graphColorMetric:
		return "metric"
	case graphColorMono:
		return "mono"
	default:
		return "gradient"
	}
}

func (m logColorMode) String() string {
	switch m {
	case logColorSeverity:
		return "severity"
	case logColorHTTP:
		return "http"
	case logColorMono:
		return "mono"
	default:
		return "full"
	}
}

func (a appLogMode) String() string {
	switch a {
	case appLogOn:
		return "on"
	case appLogSave:
		return "save"
	default:
		return "off"
	}
}

func (p aiProvider) String() string {
	switch p {
	case aiProviderOpenAI:
		return "openai"
	case aiProviderGemini:
		return "gemini"
	case aiProviderCustom:
		return "custom"
	default:
		return "anthropic"
	}
}

func (m *Model) openLogFilter() {
	m.overlay = overlayLogFilter
	m.logDraft = m.logFilter
}

// applyLiveLogFilter re-applies logDraft as the active filter on every
// keystroke while overlayLogFilter is open — see handleOverlayKey's
// overlayLogFilter case. There's no separate "commit" step anymore
// (enter just stops editing; esc clears via clearLogFilter): the filter,
// the hidden/shown lines, and the highlighted matches (renderLogLine)
// are all live as the user types, not applied only once they finish.
func (m *Model) applyLiveLogFilter() {
	m.logFilter = strings.TrimSpace(m.logDraft)
	m.clampLogScroll()
	m.saveLogViewState()
}

func (m *Model) setLogSeverityFilter(filter logSeverityFilter) {
	m.logLevel = filter
	m.clampLogScroll()
	m.saveLogViewState()
	m.status, m.statusErr = "log filter: "+filterStatus(m.logFilter, m.logLevel), false
}

func (m *Model) clearLogFilter() {
	m.logFilter = ""
	m.logDraft = ""
	m.logLevel = logSeverityAll
	m.followLogs()
	m.status, m.statusErr = "log filter cleared", false
}

func (m *Model) scrollLogs(delta int) {
	lines := len(m.visibleLogLines())
	if lines == 0 {
		m.logScroll = 0
		m.logFollow = true
		m.saveLogViewState()
		return
	}
	visible := m.logVisibleRows()
	if m.logFollow {
		m.logScroll = max(0, lines-visible)
	}
	m.logFollow = false
	m.logScroll += delta
	m.clampLogScroll()
	m.saveLogViewState()
}

// pauseLogs stops auto-following at the current bottom line, without
// moving the view — unlike scrollLogs(0), which pins logScroll to the
// same position but then calls clampLogScroll, whose own "scrolled to the
// bottom" check immediately flips logFollow back to true, making a
// same-position pause a no-op. Setting logFollow here directly, after
// pinning the position, sidesteps that: a new incoming line while paused
// is then correctly ignored (see the logChan drain loop's `if
// m.logFollow` guard) rather than silently resuming.
func (m *Model) pauseLogs() {
	lines := len(m.visibleLogLines())
	if lines == 0 {
		m.logScroll = 0
		m.logFollow = true // nothing to pause on — trivially caught up
		m.saveLogViewState()
		return
	}
	m.logScroll = max(0, lines-m.logVisibleRows())
	m.logFollow = false
	m.saveLogViewState()
}

func (m *Model) followLogs() {
	m.logFollow = true
	m.clampLogScroll()
	m.saveLogViewState()
}

func (m *Model) clampLogScroll() {
	lines := len(m.visibleLogLines())
	if lines == 0 {
		m.logScroll = max(0, m.logScroll)
		return
	}
	visible := m.logVisibleRows()
	maxScroll := max(0, lines-visible)
	if m.logFollow {
		m.logScroll = maxScroll
		return
	}
	m.logScroll = clamp(m.logScroll, 0, maxScroll)
	if m.logScroll >= maxScroll {
		m.logFollow = true
	}
}

func (m Model) logVisibleRows() int {
	headerRows := 1
	return max(1, m.activityVisibleRows()-headerRows)
}

func (m Model) treeVisibleRows() int {
	return max(1, m.paneContentRows()-m.paneActionStripRows(paneTree))
}

func (m Model) activityVisibleRows() int {
	return max(1, m.paneContentRows()-m.paneActionStripRows(paneActivity))
}

// problemsInsightRows is the fixed row allowance for the rule-based insight
// block beneath the Problems list — enough for a few sentences without
// eating the whole pane, but never so much it leaves the list with nothing
// on a short terminal, hence the total-1-for-divider floor shared with
// problemsListRows below.
func (m Model) problemsInsightRows() int {
	total := m.activityVisibleRows()
	want := 6
	// A real AI response is meant to run several sentences (the prompt
	// itself asks for 3-6) — the plain rule-based insight's small fixed
	// budget was truncating it well before it naturally ended. Give it
	// room to actually fit instead, still bounded by what's left after the
	// list keeps its own minimum below.
	if m.aiInsightActive() {
		want = 40
	}
	if ceiling := total - 1 - 3; want > ceiling { // leave the list at least 3 rows
		want = ceiling
	}
	return max(2, want)
}

// aiInsightActive reports whether the Problems pane's insight block should
// currently be showing AI content (loading, a result, or an error) instead
// of the plain rule-based text — true exactly when there's AI state that
// actually belongs to whatever problem row is currently selected (see
// currentProblem/aiAnalysisFor), same guard problemInsightText applies.
func (m Model) aiInsightActive() bool {
	current := m.currentProblem(m.snapshotProblems())
	if current == nil || m.aiAnalysisFor != current.id {
		return false
	}
	return m.aiAnalyzing || m.aiAnalysisErr != nil || m.aiAnalysis != ""
}

// problemsListRows is what's left of the Problems pane for the scrollable
// problem list once the insight block and its divider are accounted for —
// same subtract-from-activityVisibleRows shape as logVisibleRows above.
func (m Model) problemsListRows() int {
	return max(3, m.activityVisibleRows()-1-m.problemsInsightRows())
}

func (m Model) treeVisibleStart() int {
	start, _ := visibleRange(len(m.rows), m.cursor, m.treeVisibleRows())
	return start
}

func (m *Model) saveLogViewState() {
	if m.logViews == nil {
		m.logViews = map[domain.ResourceID]logViewState{}
	}
	id := m.logViewID
	if id.ID == "" {
		id = m.selectedID
	}
	if id.ID == "" {
		return
	}
	m.logViews[id] = logViewState{
		filter: m.logFilter,
		level:  m.logLevel,
		scroll: m.logScroll,
		follow: m.logFollow,
	}
	m.logViewID = id
}

func (m *Model) restoreLogViewState(id domain.ResourceID) {
	if m.logViews == nil {
		m.logViews = map[domain.ResourceID]logViewState{}
	}
	draft := m.logDraft
	state, ok := m.logViews[id]
	if !ok {
		state = logViewState{follow: true}
	}
	m.logFilter = state.filter
	m.logDraft = state.filter
	if m.overlay == overlayLogFilter {
		m.logDraft = draft
	}
	m.logLevel = state.level
	m.logScroll = state.scroll
	m.logFollow = state.follow
	if !ok {
		m.logFollow = true
	}
	m.logViewID = id
	m.clampLogScroll()
}

func filterStatus(query string, level logSeverityFilter) string {
	query = strings.TrimSpace(query)
	status := level.String()
	if query != "" {
		status += " matching " + query
	}
	return status
}

func (f logSeverityFilter) String() string {
	switch f {
	case logSeverityErrors:
		return "errors"
	case logSeverityWarnings:
		return "warnings"
	case logSeverityInfo:
		return "info"
	default:
		return "all"
	}
}

func activityModeName(mode activityMode) string {
	switch mode {
	case activityLogs:
		return "logs"
	case activityStats:
		return "stats"
	default:
		return "problems"
	}
}

func onOff(value bool) string {
	if value {
		return "on"
	}
	return "off"
}

func formatRefreshInterval(interval time.Duration) string {
	if interval <= 0 {
		interval = defaultSettings().StatsRefresh
	}
	if interval%time.Second == 0 {
		return fmt.Sprintf("%ds", int(interval/time.Second))
	}
	return interval.String()
}

func modIndex(value, size int) int {
	if size <= 0 {
		return 0
	}
	value %= size
	if value < 0 {
		value += size
	}
	return value
}

func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action != tea.MouseActionPress {
		return m, nil
	}
	if m.overlay == overlayDashboard {
		return m.handleDashboardMouse(msg)
	}
	if m.overlay == overlayHelp {
		m.handleHelpMouse(msg)
		return m, nil
	}
	if m.overlay != overlayNone && m.overlay != overlayLogFilter {
		return m, nil
	}
	if msg.Y < 1 || msg.Y >= m.height-1 || msg.X < 0 || msg.X >= m.width {
		return m, nil
	}
	hovered, bodyTop := m.focus, 2
	if m.compactLayout() {
		if msg.Y == 1 && msg.Button == tea.MouseButtonLeft && m.overlay == overlayNone {
			tabWidth := max(1, m.width/3)
			m.focus = pane(min(2, msg.X/tabWidth))
			return m, nil
		}
	} else {
		bodyTop = 3
		switch {
		case m.logsExpanded:
			hovered = paneActivity
		case msg.X < m.leftPaneWidth():
			hovered = paneTree
		case msg.X < m.leftPaneWidth()+m.centerPaneWidth():
			hovered = paneActivity
		default:
			hovered = paneInspector
		}
	}
	if m.overlay == overlayLogFilter && hovered != paneActivity {
		return m, nil
	}

	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		if msg.Y < bodyTop {
			return m, nil
		}
		delta := 1
		if msg.Button == tea.MouseButtonWheelUp {
			delta = -1
		}
		m.focus = hovered
		switch hovered {
		case paneTree:
			cmd := m.focusTreeIndex(m.cursor + delta)
			return m, cmd
		case paneActivity:
			if m.mode == activityProblems {
				m.moveProblemCursor(delta)
			} else if m.mode == activityLogs {
				m.scrollLogs(delta)
			}
		case paneInspector:
			m.moveInspectorCursor(delta)
		}
	case tea.MouseButtonLeft:
		previousFocus := m.focus
		problemRows := max(1, m.problemsListRows()-1)
		treeStart, treeRows := m.treeVisibleStart(), m.treeVisibleRows()
		m.focus = hovered
		offset := msg.Y - bodyTop
		switch hovered {
		case paneTree:
			if offset >= 0 && offset < min(len(m.rows), treeRows) {
				cmd := m.focusTreeIndex(treeStart + offset)
				return m, cmd
			}
		case paneActivity:
			if m.mode == activityProblems && offset >= 1 && offset <= problemRows {
				problems := m.snapshotProblems()
				start, end := 0, min(len(problems), problemRows)
				if previousFocus == paneActivity {
					start, end = visibleRange(len(problems), m.problemCursor, problemRows)
				}
				if index := start + offset - 1; index < end {
					return m.selectProblem(index)
				}
			}
		case paneInspector:
			if cursor, ok := m.inspectorCursorAtScreenY(offset + 3); ok {
				m.inspectorCursor = cursor
				m.clampInspectorScroll(m.inspectorRows())
			}
		}
	}
	return m, nil
}

func (m Model) inspectorCursorAtScreenY(y int) (int, bool) {
	rowOffset := y - 3
	budget := max(1, m.inspectorVisibleRows()-m.paneActionStripRows(paneInspector))
	if rowOffset < 0 || rowOffset >= budget {
		return 0, false
	}
	layout := inspectorLineLayout(m.inspectorRows())
	line := m.inspectorScroll + rowOffset
	if line < 0 || line >= len(layout) || layout[line] < 0 {
		return 0, false
	}
	return layout[line], true
}

// handleDashboardMouse mirrors handleMouse's wheel-scroll/left-click
// shape for the Dashboard overlay specifically: wheel moves the row
// selection the same way it moves the tree cursor elsewhere, and a left
// click either selects-and-opens a container row (dashboardOpenSelected,
// reusing the same path Enter takes) or the bottom status row's "View
// problems" action (dashboardOpenProblems, the same path "p" takes) —
// see dashboardHitTest for how a click's screen coordinates map back to
// a row.
func (m Model) handleDashboardMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.dashboardMoveCursor(-1)
		return m, nil
	case tea.MouseButtonWheelDown:
		m.dashboardMoveCursor(1)
		return m, nil
	case tea.MouseButtonLeft:
		row, isStatusRow, ok := m.dashboardHitTest(msg)
		if !ok {
			return m, nil
		}
		if isStatusRow {
			return m.dashboardOpenProblems()
		}
		m.dashboardCursor, m.dashboardCursorID = row, domain.ResourceID{}
		return m.dashboardOpenSelected()
	}
	return m, nil
}

// moveInspectorCursor moves the Inspector pane's row cursor through the same
// logical rows renderInspector shows, including the title and section headers,
// then keeps inspectorScroll positioned so the cursor's row stays visible.
func (m *Model) moveInspectorCursor(delta int) {
	rows := m.inspectorRows()
	if len(rows) == 0 {
		m.inspectorCursor = 0
		m.inspectorScroll = 0
		return
	}
	m.inspectorCursor = clamp(m.inspectorCursor+delta, 0, len(rows)-1)
	m.clampInspectorScroll(rows)
}

// clampInspectorScroll keeps inspectorScroll positioned so the cursor's
// logical row is fully visible within the pane's current row budget. A field
// can span multiple screen lines (Env/Labels join entries with literal
// newlines), so this can't just clamp a single line index the way a 1:1 row-to-
// line pane would — it uses inspectorLineLayout to find the cursor row's full
// screen-line span first.
func (m *Model) clampInspectorScroll(rows []inspectorRow) {
	lineRow := inspectorLineLayout(rows)
	budget := max(1, m.inspectorVisibleRows()-m.paneActionStripRows(paneInspector))
	total := len(lineRow)
	if total == 0 {
		m.inspectorScroll = 0
		return
	}
	first, last := -1, -1
	for i, r := range lineRow {
		if r != m.inspectorCursor {
			continue
		}
		if first == -1 {
			first = i
		}
		last = i
	}
	if first >= 0 {
		if first < m.inspectorScroll {
			m.inspectorScroll = first
		}
		if last >= m.inspectorScroll+budget {
			m.inspectorScroll = last - budget + 1
		}
	}
	m.inspectorScroll = clamp(m.inspectorScroll, 0, max(0, total-budget))
}

func (m *Model) scrollAppLog(delta int) {
	maxScroll := max(0, len(m.appLogLines)-m.appLogBodyBudget())
	m.appLogScroll = clamp(m.appLogScroll+delta, 0, maxScroll)
}

func (m Model) inspectorVisibleRows() int {
	return m.paneContentRows()
}

func (m Model) paneActionStripRows(pane pane) int {
	if m.focus != pane {
		return 0
	}
	if m.height < 10 {
		return 0
	}
	return 1
}

func (m Model) paneContentRows() int {
	if m.compactLayout() {
		return max(1, m.height-3)
	}
	return max(1, m.height-5)
}

func (m *Model) moveCursor(delta int) {
	_ = m.focusTreeIndex(m.cursor + delta)
}

func (m *Model) moveProblemCursor(delta int) {
	problems := m.snapshotProblems()
	if len(problems) == 0 {
		m.problemCursor = 0
		return
	}
	m.problemCursor = clamp(m.problemCursor+delta, 0, len(problems)-1)
}

func (m *Model) syncProblemCursor() {
	problems := m.snapshotProblems()
	if len(problems) == 0 {
		m.problemCursor = 0
		return
	}
	for i, problem := range problems {
		if problem.id == m.selectedID {
			m.problemCursor = i
			return
		}
	}
	m.problemCursor = clamp(m.problemCursor, 0, len(problems)-1)
}

func (m Model) selectProblem(index int) (tea.Model, tea.Cmd) {
	problems := m.snapshotProblems()
	if len(problems) == 0 {
		return m, nil
	}
	index = clamp(index, 0, len(problems)-1)
	m.problemCursor = index
	if !m.revealTreeContainer(problems[index].id) {
		return m, nil
	}
	m.focus = paneTree
	return m, m.loadSelectedCmd()
}

// dashboardMoveCursor moves the Dashboard overlay's row selection by
// delta, clamped to the overlay's own currently-visible container list
// (see dashboardBodyPlan) — mirrors moveProblemCursor's shape for the
// Problems pane.
func (m *Model) dashboardMoveCursor(delta int) {
	shown, _, _, _, _ := m.dashboardBodyPlan()
	if len(shown) == 0 {
		m.dashboardCursor = 0
		return
	}
	index := clamp(m.dashboardSelectedIndex(shown)+delta, 0, len(shown)-1)
	m.dashboardCursor = index
	m.dashboardCursorID = shown[index].ID
	m.dashboardCursorActive = true
}

// dashboardCycleSort advances the Dashboard's sort mode, pinning the cursor
// to its current container first so the highlight follows it to its new row.
func (m *Model) dashboardCycleSort() {
	if shown, _, _, _, _ := m.dashboardBodyPlan(); m.dashboardCursorActive && len(shown) > 0 {
		m.dashboardCursorID = shown[m.dashboardSelectedIndex(shown)].ID
	}
	m.dashboardSort = (m.dashboardSort + 1) % dashboardSortModeCount
}

// dashboardOpenSelected closes the Dashboard and focuses the inspector on
// the currently highlighted row's container — reusing moveTreeCursorTo/
// loadSelectedCmd, the same path selectProblem uses to jump from the
// Problems pane into the tree, rather than inventing a second "select a
// container" workflow.
func (m Model) dashboardOpenSelected() (tea.Model, tea.Cmd) {
	shown, _, _, _, _ := m.dashboardBodyPlan()
	if len(shown) == 0 {
		return m, nil
	}
	index := m.dashboardSelectedIndex(shown)
	if !m.revealTreeContainer(shown[index].ID) {
		return m, nil
	}
	m.overlay = overlayNone
	m.focus = paneInspector
	return m, m.loadSelectedCmd()
}

// dashboardOpenProblems closes the Dashboard and opens the Problems pane
// — the exact same focus/mode change the global "p" key performs
// (handleKey's own "p" case), just also reachable while the Dashboard
// overlay has the key/mouse focus.
func (m Model) dashboardOpenProblems() (tea.Model, tea.Cmd) {
	m.overlay = overlayNone
	m.focus = paneActivity
	m.mode = activityProblems
	m.syncProblemCursor()
	return m, nil
}

func (m *Model) moveTreeCursorTo(id domain.ResourceID) bool {
	for i, row := range m.rows {
		if row.container != nil && row.container.ID == id {
			m.cursor = i
			m.focusedTreeKey = row.key()
			m.selectedID = id
			return true
		}
	}
	return false
}

func (m *Model) revealTreeContainer(id domain.ResourceID) bool {
	if m.moveTreeCursorTo(id) {
		return true
	}
	for _, project := range m.snapshot.Projects {
		for _, service := range project.Services {
			for _, container := range service.Containers {
				if container.ID == id && m.collapsed[project.Name] {
					delete(m.collapsed, project.Name)
					m.rows = m.buildRows()
					if m.moveTreeCursorTo(id) {
						return true
					}
				}
			}
		}
	}
	if m.filter != "" {
		m.filter = ""
		m.rows = m.buildRows()
		if m.moveTreeCursorTo(id) {
			m.status, m.statusErr = "Cleared the container filter to show the selected container", false
			return true
		}
	}
	return false
}

func (m Model) currentRow() *treeRow {
	if len(m.rows) == 0 || m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	return &m.rows[m.cursor]
}

func (r treeRow) key() treeRowKey {
	if r.container != nil {
		return treeRowKey{
			valid:       true,
			kind:        rowContainer,
			containerID: r.container.ID,
		}
	}
	return treeRowKey{
		valid:   true,
		kind:    r.kind,
		label:   r.label,
		project: r.project,
		service: r.service,
	}
}

func (m *Model) syncFocusedTreeKey() {
	if row := m.currentRow(); row != nil {
		m.focusedTreeKey = row.key()
		return
	}
	m.focusedTreeKey = treeRowKey{}
}

func (m *Model) focusTreeIndex(index int) tea.Cmd {
	if len(m.rows) == 0 {
		m.cursor = 0
		m.focusedTreeKey = treeRowKey{}
		m.clearSelectedContainer()
		return nil
	}
	m.cursor = clamp(index, 0, len(m.rows)-1)
	m.syncFocusedTreeKey()
	return m.applyFocusedTreeRow()
}

func (m *Model) applyFocusedTreeRow() tea.Cmd {
	row := m.currentRow()
	if row == nil || row.container == nil {
		m.clearSelectedContainer()
		return nil
	}
	m.selectedID = row.container.ID
	return m.loadSelectedCmd()
}

func (m *Model) clearSelectedContainer() {
	if m.selectedID.ID != "" || m.stackLogs != "" {
		m.saveLogViewState()
	}
	m.selectedID = domain.ResourceID{}
	m.selected = nil
	m.stats = nil
	m.statsID = domain.ResourceID{}
	m.statsLoading = false
	m.statsErr = nil
	m.inspectorScroll = 0
	m.inspectorCursor = 0
	if m.logCancel != nil {
		m.logCancel()
		m.logCancel = nil
	}
	m.logChan = nil
	m.logLines = nil
	m.logErr = nil
	m.logReplaceOnDrain = false
	m.logLoading = false
	m.stackLogs = ""
}

func (m *Model) restoreFocusedTreeRow(previousCursor int, selectInitial bool) tea.Cmd {
	if len(m.rows) == 0 {
		m.cursor = 0
		m.focusedTreeKey = treeRowKey{}
		m.clearSelectedContainer()
		return nil
	}
	if m.focusedTreeKey.valid && m.moveTreeCursorToKey(m.focusedTreeKey) {
		if row := m.currentRow(); row.kind == rowProject && row.project == m.stackLogs {
			return nil
		}
		return m.applyFocusedTreeRow()
	}
	if !m.focusedTreeKey.valid && selectInitial {
		if m.selectFirstContainer() {
			return m.loadSelectedCmd()
		}
	}
	m.cursor = clamp(previousCursor, 0, len(m.rows)-1)
	m.syncFocusedTreeKey()
	m.clearSelectedContainer()
	return nil
}

// findContainerRowKey locates the container row for a just-created/adopted
// Compose service by (project, service) — the only identifying info a
// createDoneMsg for Compose carries, since it has no container ID (see
// pendingSelectProject).
func (m Model) findContainerRowKey(project, service string) (treeRowKey, bool) {
	for _, row := range m.rows {
		if row.kind == rowContainer && row.project == project && row.service == service {
			return row.key(), true
		}
	}
	return treeRowKey{}, false
}

// findProjectRowKey is findContainerRowKey's counterpart for a stack
// create/edit, which has no single service to land on — locates the
// project's own header row instead.
func (m Model) findProjectRowKey(project string) (treeRowKey, bool) {
	for _, row := range m.rows {
		if row.kind == rowProject && row.project == project {
			return row.key(), true
		}
	}
	return treeRowKey{}, false
}

func (m *Model) moveTreeCursorToKey(key treeRowKey) bool {
	if !key.valid {
		return false
	}
	for i, row := range m.rows {
		if row.key() == key {
			m.cursor = i
			m.focusedTreeKey = key
			return true
		}
	}
	return false
}

func (m *Model) selectFirstContainer() bool {
	for i, row := range m.rows {
		if row.container != nil {
			m.cursor = i
			m.focusedTreeKey = row.key()
			m.selectedID = row.container.ID
			return true
		}
	}
	m.cursor = clamp(m.cursor, 0, len(m.rows)-1)
	m.syncFocusedTreeKey()
	m.clearSelectedContainer()
	return false
}

func (m Model) selectedContainer() *domain.Container {
	if row := m.currentRow(); row != nil && row.container != nil {
		return row.container
	}
	if m.selectedID.ID != "" {
		return m.selected
	}
	return nil
}

func (m Model) buildRows() []treeRow {
	query := strings.ToLower(strings.TrimSpace(m.filter))
	matches := func(ctr domain.Container) bool {
		if query == "" {
			return true
		}
		return strings.Contains(ctr.SearchText(), query)
	}
	var rows []treeRow
	for _, project := range m.snapshot.Projects {
		stackRows := []treeRow{}
		for _, service := range project.Services {
			for _, ctr := range service.Containers {
				if matches(ctr) {
					c := ctr
					stackRows = append(stackRows, treeRow{kind: rowContainer, label: ctr.DisplayName(), project: project.Name, service: service.Name, container: &c})
				}
			}
		}
		switch len(stackRows) {
		case 0:
			if query == "" {
				rows = append(rows, treeRow{kind: rowProject, label: project.Name, project: project.Name})
			}
		case 1:
			rows = append(rows, stackRows[0])
		default:
			rows = append(rows, treeRow{kind: rowProject, label: project.Name, project: project.Name})
			if query != "" || !m.collapsed[project.Name] {
				for _, row := range stackRows {
					row.depth = 1
					rows = append(rows, row)
				}
			}
		}
	}
	if len(m.snapshot.Standalone) > 0 {
		for _, ctr := range m.snapshot.Standalone {
			if matches(ctr) {
				c := ctr
				rows = append(rows, treeRow{kind: rowContainer, label: ctr.DisplayName(), container: &c})
			}
		}
	}
	return rows
}

func (m Model) refreshCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		snapshot, err := m.provider.Snapshot(ctx)
		return snapshotMsg{epoch: m.systemEpoch, snapshot: snapshot, err: err}
	}
}

func (m *Model) loadSelectedCmd() tea.Cmd {
	selected := m.selectedContainer()
	if selected == nil {
		return nil
	}
	id := selected.ID
	m.selectedID = id
	provider, epoch := m.provider, m.systemEpoch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ctr, err := provider.Container(ctx, id)
		return detailMsg{epoch: epoch, id: id, container: ctr, err: err}
	}
}

func (m Model) loadStatsCmd(id domain.ResourceID) tea.Cmd {
	if id.ID == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		stats, err := m.provider.ContainerStats(ctx, id)
		if stats.ID.ID == "" {
			stats.ID = id
		}
		return statsMsg{epoch: m.systemEpoch, stats: stats, err: err}
	}
}

func (m Model) nextStatsTickCmd(id domain.ResourceID) tea.Cmd {
	if m.mode != activityStats || id.ID == "" || id != m.selectedID {
		return nil
	}
	interval := m.settings.StatsRefresh
	if interval <= 0 {
		interval = defaultSettings().StatsRefresh
	}
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return statsTickMsg{id: id}
	})
}

// dashboardRefreshCmd fans out one ContainerStats fetch per currently
// running container (stopped/dead ones have nothing to graph) and re-arms
// itself on a timer — the Dashboard overlay's own polling loop, kept
// independent of loadStatsCmd/nextStatsTickCmd's single-selected-container
// loop above (see dashboardStatsMsg/dashboardTickMsg). Returns nil once the
// overlay's been closed, so a stray tick that fires just after Esc doesn't
// keep dispatching fetches for a screen nobody's looking at.
func (m Model) dashboardRefreshCmd() tea.Cmd {
	if m.overlay != overlayDashboard {
		return nil
	}
	provider := m.provider
	var cmds []tea.Cmd
	now := time.Now()
	for _, ctr := range m.snapshotContainers() {
		if !ctr.IsRunning() {
			continue
		}
		id := ctr.ID
		meta, haveMeta := m.dashboardMeta[id]
		needMeta := !haveMeta || now.Sub(meta.fetched) > dashboardMetaTTL
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			stats, err := provider.ContainerStats(ctx, id)
			if stats.ID.ID == "" {
				stats.ID = id
			}
			msg := dashboardStatsMsg{stats: stats, err: err}
			if needMeta {
				inspectCtx, inspectCancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer inspectCancel()
				if inspected, inspectErr := provider.Container(inspectCtx, id); inspectErr == nil {
					msg.hasMeta, msg.restarts = true, inspected.RestartCount
				}
			}
			return msg
		})
	}
	cmds = append(cmds, dashboardTickCmd(m.settings.StatsRefresh))
	return tea.Batch(cmds...)
}

func dashboardTickCmd(interval time.Duration) tea.Cmd {
	if interval <= 0 {
		interval = defaultSettings().StatsRefresh
	}
	return tea.Tick(interval, func(time.Time) tea.Msg { return dashboardTickMsg{} })
}

// statsHistorySamples is how many samples of each metric statsHistory
// retains — a sample count, not a duration, so it scales with whatever
// statsRefresh interval is configured (~6 minutes at the 2s default).
// renderSparkline/dashboardSpark already trim to however many samples fit
// the available render width, so a wider row simply gets to show more of
// this before it starts scrolling.
const statsHistorySamples = 180

func (m *Model) appendStats(stats domain.ContainerStats) {
	if m.statsHistory == nil {
		m.statsHistory = map[domain.ResourceID]statsHistory{}
	}
	history := m.statsHistory[stats.ID]
	history.CPU = appendFloatHistory(history.CPU, stats.CPUPercent, statsHistorySamples)
	history.Memory = appendUintHistory(history.Memory, stats.MemoryUsage, statsHistorySamples)
	if history.lastStats != nil {
		history.NetworkRx = appendUintHistory(history.NetworkRx, counterDelta(history.lastStats.NetworkRx, stats.NetworkRx), statsHistorySamples)
		history.NetworkTx = appendUintHistory(history.NetworkTx, counterDelta(history.lastStats.NetworkTx, stats.NetworkTx), statsHistorySamples)
		history.BlockTotal = appendUintHistory(history.BlockTotal, counterDelta(history.lastStats.BlockRead+history.lastStats.BlockWrite, stats.BlockRead+stats.BlockWrite), statsHistorySamples)
	}
	history.PIDs = appendUintHistory(history.PIDs, stats.PIDs, statsHistorySamples)
	history.maxCPU = maxFloat(history.maxCPU, stats.CPUPercent)
	history.maxMemory = maxUint(history.maxMemory, stats.MemoryUsage)
	if len(history.NetworkRx) > 0 {
		history.maxNetwork = maxUint(history.maxNetwork, maxUint(history.NetworkRx[len(history.NetworkRx)-1], history.NetworkTx[len(history.NetworkTx)-1]))
	}
	if len(history.BlockTotal) > 0 {
		history.maxBlock = maxUint(history.maxBlock, history.BlockTotal[len(history.BlockTotal)-1])
	}
	history.maxPIDs = maxUint(history.maxPIDs, stats.PIDs)
	copied := stats
	history.lastStats = &copied
	m.statsHistory[stats.ID] = history
}

// appendFleetHistory adds one aggregate sample to the Dashboard header's
// CPU/network trend rings from the current fleetSummary — called once per
// poll interval (dashboardTickMsg), not once per container response, so
// the two series stay evenly spaced regardless of how many containers the
// fan-out covered. Same 24-sample cap as every per-container series.
func (m *Model) appendFleetHistory() {
	summary := m.fleetSummary()
	m.fleetCPUHistory = appendFloatHistory(m.fleetCPUHistory, summary.totalCPU, statsHistorySamples)
	m.fleetNetHistory = appendUintHistory(m.fleetNetHistory, summary.netRxRate+summary.netTxRate, statsHistorySamples)
}

func counterDelta(previous, current uint64) uint64 {
	if current < previous {
		return 0
	}
	return current - previous
}

func appendFloatHistory(values []float64, value float64, limit int) []float64 {
	values = append(values, value)
	if len(values) > limit {
		values = values[len(values)-limit:]
	}
	return values
}

func appendUintHistory(values []uint64, value uint64, limit int) []uint64 {
	values = append(values, value)
	if len(values) > limit {
		values = values[len(values)-limit:]
	}
	return values
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func maxUint(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

// startStopLabel names the toggle by what it will actually do to the
// selected container, so the completion/error status says "stop web" rather
// than a generic "start/stop" that doesn't reveal which way it went.
func (m Model) startStopLabel() string {
	selected := m.selectedContainer()
	if selected == nil {
		return "start/stop"
	}
	verb := "start"
	if selected.IsRunning() {
		verb = "stop"
	}
	return verb + " " + selected.DisplayName()
}

func (m Model) pauseLabel() string {
	selected := m.selectedContainer()
	if selected == nil {
		return "pause"
	}
	if selected.State == domain.StatePaused {
		return "unpause " + selected.DisplayName()
	}
	return "pause " + selected.DisplayName()
}

func (m Model) actionCmd(id actions.ID, label string) tea.Cmd {
	selected := m.selectedContainer()
	if selected == nil {
		return nil
	}
	var command *actions.Command
	for _, item := range actions.Catalog(selected) {
		if item.ID == id {
			itemCopy := item
			command = &itemCopy
			break
		}
	}
	if command == nil || command.Run == nil || !command.Enabled {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := command.Run(ctx, m.provider, selected)
		return actionDoneMsg{label: label, err: err}
	}
}

func (m Model) startEventsCmd() tea.Cmd {
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(context.Background())
		events, err := provider.Events(ctx)
		if err != nil {
			cancel()
			return eventsStartedMsg{epoch: m.systemEpoch, err: err}
		}
		return eventsStartedMsg{epoch: m.systemEpoch, events: events, cancel: cancel}
	}
}

func (m *Model) advanceEventBackoff() {
	if m.eventBackoff <= 0 {
		m.eventBackoff = time.Second
	} else {
		m.eventBackoff *= 2
		if m.eventBackoff > 30*time.Second {
			m.eventBackoff = 30 * time.Second
		}
	}
}

func (m Model) eventsReconnectCmd() tea.Cmd {
	backoff := m.eventBackoff
	if backoff <= 0 {
		backoff = time.Second
	}
	return tea.Tick(backoff, func(time.Time) tea.Msg { return eventsReconnectTickMsg{epoch: m.systemEpoch} })
}

func (m Model) eventRefreshTickCmd() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return eventRefreshTickMsg{epoch: m.systemEpoch} })
}

func waitForContainerEvent(events <-chan domain.ContainerEvent, epoch uint64) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		if !ok {
			return eventStreamClosedMsg{epoch: epoch}
		}
		return containerEventMsg{epoch: epoch, event: event}
	}
}

func (m Model) startLogsCmd(id domain.ResourceID) tea.Cmd {
	if id.ID == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := m.provider.Logs(ctx, id, app.LogOptions{Tail: "300", Follow: true})
		if err != nil {
			cancel()
			return logsStartedMsg{epoch: m.systemEpoch, id: id, err: err}
		}
		lines := make(chan string, 256)
		go readLogLines(stream, lines, cancel, ctx.Done())
		return logsStartedMsg{epoch: m.systemEpoch, id: id, lines: lines, cancel: cancel, done: ctx.Done()}
	}
}

// openStackLogs switches the log pane to the merged logs of every service
// container in project. It reuses logChan/logLines/logCancel, so filtering,
// pausing, following and copying behave exactly as for one container.
func (m *Model) openStackLogs(project string) tea.Cmd {
	var containers []domain.Container
	for _, p := range m.snapshot.Projects {
		if p.Name != project {
			continue
		}
		for _, service := range p.Services {
			containers = append(containers, service.Containers...)
		}
	}
	if len(containers) == 0 {
		return nil
	}
	m.saveLogViewState()
	if m.logCancel != nil {
		m.logCancel()
		m.logCancel = nil
	}
	m.stackLogs = project
	m.logChan, m.logLines, m.logErr = nil, nil, nil
	m.logViewID = domain.ResourceID{ID: "stack:" + project}
	m.restoreLogViewState(m.logViewID)
	provider := m.provider
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(context.Background())
		merged := make(chan string, 256)
		var wg sync.WaitGroup
		started := 0
		var firstErr error
		for _, ctr := range containers {
			stream, err := provider.Logs(ctx, ctr.ID, app.LogOptions{Tail: "100", Follow: true})
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			started++
			lines := make(chan string, 64)
			go readLogLines(stream, lines, func() {}, ctx.Done())
			tag := "[" + ctr.DisplayName() + "] "
			wg.Add(1)
			go func() {
				defer wg.Done()
				for line := range lines {
					select {
					case merged <- tag + line:
					case <-ctx.Done():
						return
					}
				}
			}()
		}
		if started == 0 {
			cancel()
			return stackLogsStartedMsg{epoch: m.systemEpoch, project: project, err: firstErr}
		}
		go func() {
			wg.Wait()
			close(merged)
		}()
		return stackLogsStartedMsg{epoch: m.systemEpoch, project: project, lines: merged, cancel: cancel, done: ctx.Done()}
	}
}

func tickLogs() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return logTickMsg{} })
}

func tickAbout() tea.Cmd {
	return tea.Tick(55*time.Millisecond, func(time.Time) tea.Msg { return aboutTickMsg{} })
}

// statusHoldMinDuration is how long an explicit status (success or error)
// is guaranteed to stay on screen before a routine refresh (see the
// snapshotMsg case) is allowed to clear it back to "Docker connected" on
// its own.
const statusHoldMinDuration = 6 * time.Second

// statusConnecting is the placeholder shown until the first snapshot lands.
// It isn't an explicit status worth holding: nothing re-checks the hold on a
// quiet host, so holding it would leave it on screen until the next refresh.
const statusConnecting = "connecting to Docker"

// tickStatusPulse drives the status bar's breathing connected-dot. Unlike
// tickAbout it isn't scoped to an overlay — it reschedules itself
// unconditionally for the life of the program, since the dot is part of
// the persistent status bar, not a transient screen.
func tickStatusPulse() tea.Cmd {
	return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return statusPulseTickMsg{} })
}

// tickOmarchyTheme keeps the opt-in desktop palette live. Signature polling is
// cheap; palette resolution only happens after that signature changes.
func tickOmarchyTheme() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return omarchyThemeTickMsg{} })
}

// forwardLogs relays lines from a log reader to the view's buffered channel.
// It returns as soon as done closes, so tearing down a stream never leaves it
// blocked forever sending into a channel nothing drains.
func forwardLogs(in <-chan string, out chan<- string, done <-chan struct{}) {
	defer close(out)
	for {
		select {
		case line, ok := <-in:
			if !ok {
				return
			}
			select {
			case out <- line:
			case <-done:
				return
			}
		case <-done:
			return
		}
	}
}

// maxLogLineBytes caps one log line. A longer line is delivered in
// maxLogLineBytes-sized chunks instead of failing the scanner, which would
// otherwise end the whole stream silently.
const maxLogLineBytes = 1024 * 1024

func splitLogLines(data []byte, atEOF bool) (int, []byte, error) {
	advance, token, err := bufio.ScanLines(data, atEOF)
	if advance > 0 || token != nil || err != nil {
		return advance, token, err
	}
	if len(data) >= maxLogLineBytes {
		return maxLogLineBytes, data[:maxLogLineBytes], nil
	}
	return 0, nil, nil
}

func newLogScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLogLineBytes+1)
	scanner.Split(splitLogLines)
	return scanner
}

func readLogLines(reader io.ReadCloser, lines chan<- string, cancel context.CancelFunc, done <-chan struct{}) {
	defer cancel()
	defer close(lines)
	defer reader.Close()
	scanner := newLogScanner(reader)
	for scanner.Scan() {
		select {
		case lines <- cleanDockerLogLine(scanner.Text()):
		case <-done:
			return
		}
	}
}

// cleanDockerLogLine strips any ANSI escape codes the container's own
// process wrote into its output — many apps (Portainer among them) colorize
// their own logs. Left in, those raw codes flow straight into
// renderLogLine's tokenizer and the final styled line; an embedded reset
// sequence from the container's own text ends whatthedock's own outer
// background style early, not just its own span, showing the terminal's raw
// default background for everything after it — reported live as a stray
// background color appearing right after a log line's timestamp. Stripping
// here, once, at the single choke point every log line passes through before
// display, is cheaper and more robust than trying to make the renderer
// coexist with arbitrary embedded ANSI state. Docker's multiplexed-stream
// framing is already removed by the provider's Logs (see docker.Logs).
func cleanDockerLogLine(line string) string {
	return ansi.Strip(line)
}

func sendActionProgress(progress chan string, line string) {
	if progress == nil || strings.TrimSpace(line) == "" {
		return
	}
	select {
	case progress <- line:
	default:
	}
}

// The confirm-step progress bar is cosmetic — actionProgressText (from
// drainActionProgress) is the only genuinely live signal; the percent
// number is just pacing. It ramps quickly (actionProgressStep per tick)
// up to actionProgressFastCap, so the common case — an action that
// finishes in a couple of seconds — reads as smooth, brisk progress
// instead of it looking stalled the whole time. Past that it slows to a
// trickle (actionProgressTrickleStep every actionProgressTrickleEvery
// ticks) up to actionProgressSoftCap, instead of freezing there: a slow
// pull that runs well past the fast phase must keep visibly inching
// forward, not sit at a number that looks finished when it isn't. It
// never reaches 100 on its own — only a real createDoneMsg (handled
// directly in Update, not gated on this percent at all) ever actually
// closes the overlay, so nothing here can show "100%" while the action is
// still genuinely running.
const (
	actionProgressStep         = 5
	actionProgressFastCap      = 90
	actionProgressTrickleStep  = 1
	actionProgressTrickleEvery = 8
	actionProgressSoftCap      = 99
)

// drainActionProgress does a single non-blocking receive per call (not
// drain-to-empty like drainLogs) — progress is a "latest wins" display, not
// an append-only log, so grabbing at most one fresh line per
// statusPulseTickMsg tick is correct and cheaper.
func (m *Model) drainActionProgress() {
	if m.actionProgress == nil {
		return
	}
	select {
	case line, ok := <-m.actionProgress:
		if !ok {
			m.actionProgress = nil
			return
		}
		m.actionProgressText = line
		if !(m.overlay == overlayCreate && m.createDraft.Confirming) && m.overlay != overlayHostPowerProgress {
			m.status = line
		}
	default:
	}
}

// tickHostPowerActionProgress is overlayHostPowerProgress's counterpart to
// tickCreateActionProgress — same fast-ramp-then-trickle constants, but
// without that function's createDoneReady/createDoneResult buffering:
// host-power's progress text already changes per-container (genuinely
// live, unlike a single opaque pull/create call), so there's no "flash to
// 100% instantly" look worth smoothing over — the modal just closes the
// instant the real actionDoneMsg/hostPowerNeedsPasswordMsg arrives,
// whatever percent this cosmetically reached.
func (m *Model) tickHostPowerActionProgress() {
	if !(m.busy && m.overlay == overlayHostPowerProgress) {
		return
	}
	switch {
	case m.actionProgressPercent < actionProgressFastCap:
		m.actionProgressPercent = min(actionProgressFastCap, m.actionProgressPercent+actionProgressStep)
	case m.actionProgressPercent < actionProgressSoftCap && m.statusPulseFrame%actionProgressTrickleEvery == 0:
		m.actionProgressPercent = min(actionProgressSoftCap, m.actionProgressPercent+actionProgressTrickleStep)
	}
}

func (m *Model) tickCreateActionProgress() (createDoneMsg, bool) {
	if !(m.busy && m.overlay == overlayCreate && m.createDraft.Confirming) {
		return createDoneMsg{}, false
	}
	switch {
	case m.actionProgressPercent < actionProgressFastCap:
		m.actionProgressPercent = min(actionProgressFastCap, m.actionProgressPercent+actionProgressStep)
	case m.actionProgressPercent < actionProgressSoftCap && m.statusPulseFrame%actionProgressTrickleEvery == 0:
		m.actionProgressPercent = min(actionProgressSoftCap, m.actionProgressPercent+actionProgressTrickleStep)
	}
	if m.actionProgressPercent == 100 && m.createDoneReady {
		done := m.createDoneResult
		m.createDoneReady = false
		m.createDoneResult = createDoneMsg{}
		return done, true
	}
	return createDoneMsg{}, false
}

func (m Model) finishCreateDone(msg createDoneMsg) (tea.Model, tea.Cmd) {
	m.busy = false
	m.actionProgress = nil
	m.actionProgressText = ""
	m.actionProgressPercent = 0
	m.createDoneReady = false
	m.createDoneResult = createDoneMsg{}
	verb := "create"
	switch {
	case msg.pasted:
		verb = "paste"
	case msg.edited:
		verb = "update"
	}
	if msg.err != nil {
		m.status, m.statusErr = verb+" "+msg.name+": "+friendlyDockerError(msg.err), true
		// Stay on the form instead of dumping the user back to the
		// main view — a failure here (a conflicting port is the
		// common one) is often just one field away from working, and
		// closing the overlay used to throw away everything they'd
		// typed. Drop back out of the confirm step to the editable
		// field list so they can fix it and retry; createDraft itself
		// is untouched either way. The error also goes into the
		// create-local notice, since the status bar is hidden behind
		// the overlay and a silent bounce reads as "it just closed".
		if m.overlay == overlayCreate {
			m.createDraft.Confirming = false
			m.setCreateNotice(verb+" "+msg.name+": "+friendlyDockerError(msg.err), true)
		}
		return m, nil
	}
	m.overlay = overlayNone
	if msg.id.ID != "" {
		m.selectedID = msg.id
		m.focusedTreeKey = treeRowKey{valid: true, kind: rowContainer, containerID: msg.id}
	} else if msg.service != "" {
		// Compose create/adopt has no container ID to select yet — see
		// pendingSelectProject's doc comment — resolved once the
		// refreshCmd dispatched below lands.
		m.pendingSelectProject, m.pendingSelectService = msg.project, msg.service
	} else if msg.project != "" {
		// A stack create/edit (stackComposeCmd) — no single service
		// either, land on the project row instead once refreshed.
		m.pendingSelectProject = msg.project
	}
	switch {
	case msg.pasted:
		m.status, m.statusErr = "pasted "+msg.name, false
	case msg.edited:
		m.status, m.statusErr = "updated "+msg.name, false
	default:
		m.status, m.statusErr = "created "+msg.name, false
	}
	return m, m.refreshCmd()
}

func (m *Model) drainLogs() {
	if m.logChan == nil {
		return
	}
	for {
		select {
		case line, ok := <-m.logChan:
			if !ok {
				m.logChan = nil
				m.logReplaceOnDrain = false
				return
			}
			if m.logReplaceOnDrain {
				m.logLines = nil
				m.logReplaceOnDrain = false
			}
			m.logLines = append(m.logLines, line)
			if len(m.logLines) > 1000 {
				if !m.logFollow && m.logScroll > 0 && m.matchesLogFilter(m.logLines[0]) {
					m.logScroll--
				}
				m.logLines = m.logLines[1:]
			}
			if m.logFollow {
				m.clampLogScroll()
			}
		default:
			return
		}
	}
}

func (m *Model) cleanup() {
	if m.logCancel != nil {
		m.logCancel()
		m.logCancel = nil
	}
	if m.eventCancel != nil {
		m.eventCancel()
		m.eventCancel = nil
	}
	_ = m.provider.Close()
}

func (m Model) filteredCommands() []actions.Command {
	selected := m.selectedContainer()
	query := strings.ToLower(strings.TrimSpace(m.commandFilter))
	items := actions.Catalog(selected)
	stack := m.currentRow() != nil && m.currentRow().kind == rowProject
	for i := range items {
		switch items[i].ID {
		case actions.Edit, actions.FocusLogs, actions.OpenLogFilter:
			items[i].Enabled = items[i].Enabled || stack
		}
	}
	if query != "" {
		var filtered []actions.Command
		for _, item := range items {
			haystack := strings.ToLower(item.Name + " " + string(item.ID) + " " + strings.Join(item.Aliases, " "))
			if strings.Contains(haystack, query) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	// The palette cursor indexes this slice while commandPaletteOverlay
	// renders it grouped by category, so it must already be in
	// category-priority order. Ordering only in the view left the highlight
	// and the executed command divergent: the row for "Shut down host
	// machine" was highlighted while Enter ran "Show keyboard help". See
	// commandCategoryPriority.
	sort.SliceStable(items, func(i, j int) bool {
		return commandCategoryPriority(items[i].Category) < commandCategoryPriority(items[j].Category)
	})
	return items
}

// commandCategoryPriority is the single source of truth for the command
// palette's category order, shared by filteredCommands (which the cursor
// indexes) and its render so the two can never disagree. Unknown categories
// sort last.
func commandCategoryPriority(category string) int {
	switch category {
	case "Main":
		return 0
	case "Container Management":
		return 1
	case "Docker Resources":
		return 2
	case "Container Info":
		return 3
	case "Navigation":
		return 4
	case "Settings":
		return 5
	case "System":
		return 6
	case "Utility":
		return 7
	default:
		return 8
	}
}

func friendlyDockerError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Docker operation timed out"
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "permission denied"):
		return "Docker permission denied; check access to the Docker socket"
	case strings.Contains(text, "Cannot connect to the Docker daemon"), strings.Contains(text, "connection refused"):
		return "Docker is unavailable; start Docker and refresh"
	case strings.Contains(text, "predefined address pools have been fully subnetted"):
		return "Docker's network address pool is full — press Ctrl+K → Curate Docker networks to remove unused ones (each stack's default network claims a whole address block; leftover ones from removed stacks add up)"
	case strings.Contains(text, "bind source path does not exist"):
		// Docker's raw text ("invalid mount config for type \"bind\": bind
		// source path does not exist: /path") is noisy; lead with the path
		// and the fix instead.
		path := strings.TrimSpace(text[strings.LastIndex(text, ":")+1:])
		if path != "" && !strings.Contains(path, " ") {
			return fmt.Sprintf("bind-mount source %s doesn't exist on this host — create it, or (on a paste) press t to redirect it to a placeholder", path)
		}
		return "a bind-mount source doesn't exist on this host — create it, or redirect it to a placeholder"
	case strings.Contains(text, "connection reset by peer") && strings.Contains(text, ".sock"):
		// An SSH tunnel's local socket accepted the connection, then the far
		// end refused to open the remote Docker socket (typically the remote
		// user isn't in the docker group) and ssh dropped it.
		return "the SSH tunnel is up but the remote Docker socket refused the connection; check the remote user can use Docker (for example, is in the docker group)"
	case strings.Contains(text, "toomanyrequests"), strings.Contains(text, "pull rate limit"):
		// Docker Hub throttles anonymous (and free-account) pulls per IP.
		return "Docker Hub's pull rate limit was reached — save a docker.io login (Curate Docker images → p → type an image → Ctrl+L) or wait a few hours; " + strings.TrimSpace(text)
	default:
		return text
	}
}

func clamp(value, minValue, maxValue int) int {
	if maxValue < minValue {
		return minValue
	}
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func statusGlyph(ctr domain.Container) string {
	if ctr.Restarting || ctr.State == domain.StateRestarting {
		return "▲"
	}
	switch ctr.Health {
	case domain.HealthHealthy:
		return "●"
	case domain.HealthUnhealthy:
		return "!"
	}
	switch ctr.State {
	case domain.StateRunning:
		return "●"
	case domain.StateStopped, domain.StateExited:
		return "○"
	case domain.StateDead:
		return "✖"
	default:
		return "·"
	}
}

func statusText(ctr domain.Container) string {
	if ctr.Restarting || ctr.State == domain.StateRestarting {
		return "restarting"
	}
	if ctr.Health != "" {
		return string(ctr.Health)
	}
	return string(ctr.State)
}

func formatDuration(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := time.Since(t).Round(time.Second)
	if d < time.Minute {
		return d.String()
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

var _ tea.Model = Model{}
