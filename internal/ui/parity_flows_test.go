package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

// feed sends one message through Update and returns the resulting model and
// the command it produced.
func feed(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(msg)
	next, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want ui.Model", updated)
	}
	return next, cmd
}

func keyRunes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// typeInto types s one rune at a time, as a terminal would.
func typeInto(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = feed(t, m, keyRunes(string(r)))
	}
	return m
}

// settle runs cmd and feeds its message back, returning the next model and
// the command that message produced.
func settle(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	return feed(t, m, runCmd(t, cmd))
}

func openCurator(t *testing.T, open func(Model) (tea.Model, tea.Cmd)) (Model, *fakeProvider) {
	t.Helper()
	provider := newFakeProvider()
	model := NewModel(provider)
	model.snapshot = provider.snapshot
	model.width, model.height = 120, 40
	updated, cmd := open(model)
	m, _ := settle(t, updated.(Model), cmd) // the initial list load
	return m, provider
}

func TestNetworkCreateWithN(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })

	m, _ = feed(t, m, keyRunes("N"))
	if !m.networkCreating {
		t.Fatal("N did not open the create prompt")
	}
	m = typeInto(t, m, "app-net")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = settle(t, m, cmd)

	if len(provider.createdNetworks) != 1 || provider.createdNetworks[0] != "app-net" {
		t.Fatalf("createdNetworks = %v, want [app-net]", provider.createdNetworks)
	}
	if m.networkCreating || !strings.Contains(m.networkResult, "created network app-net") {
		t.Fatalf("creating=%v result=%q, want prompt closed and a created message", m.networkCreating, m.networkResult)
	}
}

func TestNetworkCreateRejectsEmptyNameAndSurfacesProviderError(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })

	m, _ = feed(t, m, keyRunes("N"))
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !m.networkCreating || m.networkError == "" {
		t.Fatalf("empty name: cmd=%v creating=%v err=%q, want prompt kept open with an error and no create", cmd != nil, m.networkCreating, m.networkError)
	}

	provider.networkCreateErr = errors.New("boom")
	m = typeInto(t, m, "x")
	m, cmd = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = settle(t, m, cmd)
	if m.networkCreating || !strings.Contains(m.networkError, "boom") {
		t.Fatalf("creating=%v err=%q, want the provider error shown", m.networkCreating, m.networkError)
	}
}

func TestVolumeCreateWithN(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openVolumeCuration() })

	m, _ = feed(t, m, keyRunes("N"))
	m = typeInto(t, m, "data-vol")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = settle(t, m, cmd)

	if len(provider.createdVolumes) != 1 || provider.createdVolumes[0] != "data-vol" {
		t.Fatalf("createdVolumes = %v, want [data-vol]", provider.createdVolumes)
	}
	if !strings.Contains(m.volumeResult, "created volume data-vol") {
		t.Fatalf("volumeResult = %q, want a created message", m.volumeResult)
	}

	provider.volumeCreateErr = errors.New("nope")
	m, _ = feed(t, m, keyRunes("N"))
	m = typeInto(t, m, "y")
	m, cmd = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = settle(t, m, cmd)
	if !strings.Contains(m.volumeError, "nope") {
		t.Fatalf("volumeError = %q, want the provider error shown", m.volumeError)
	}
}

func TestImagePullDirectReference(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })

	m, _ = feed(t, m, keyRunes("p"))
	if m.imagePullStage != imagePullPrompt {
		t.Fatalf("stage = %v, want prompt after p", m.imagePullStage)
	}
	m = typeInto(t, m, "nginx:1.25")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.imagePullStage != imagePullPulling || m.imagePullTarget != "nginx:1.25" {
		t.Fatalf("stage=%v target=%q, want pulling nginx:1.25 (a tagged ref skips tag listing)", m.imagePullStage, m.imagePullTarget)
	}
	m, _ = settle(t, m, cmd)

	if len(provider.pulled) != 1 || provider.pulled[0] != "nginx:1.25" {
		t.Fatalf("pulled = %v, want [nginx:1.25]", provider.pulled)
	}
	if m.imagePullStage != imagePullNone || !strings.Contains(m.imageResult, "pulled nginx:1.25") {
		t.Fatalf("stage=%v result=%q, want finished with a pulled message", m.imagePullStage, m.imageResult)
	}
}

func TestImagePullTagPicker(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	m.imagePullStage = imagePullTags
	m.imagePullRef = "linuxserver/radarr"

	// A reply for a different repository (the user moved on) is ignored.
	stale, _ := feed(t, m, imageTagsMsg{ref: "other", tags: []string{"x"}})
	if len(stale.imagePullTags) != 0 {
		t.Fatalf("stale tags applied: %v", stale.imagePullTags)
	}

	m, _ = feed(t, m, imageTagsMsg{ref: "linuxserver/radarr", tags: []string{"4.0", "5.0", "latest"}})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.imagePullTarget != "linuxserver/radarr:5.0" {
		t.Fatalf("target = %q, want linuxserver/radarr:5.0", m.imagePullTarget)
	}
	settle(t, m, cmd)
	if len(provider.pulled) != 1 || provider.pulled[0] != "linuxserver/radarr:5.0" {
		t.Fatalf("pulled = %v, want [linuxserver/radarr:5.0]", provider.pulled)
	}
}

func TestImagePullTagListErrorReturnsToPrompt(t *testing.T) {
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	m.imagePullStage = imagePullTags
	m.imagePullRef = "private/app"
	m, _ = feed(t, m, imageTagsMsg{ref: "private/app", err: errors.New("registry: authentication required")})
	if m.imagePullStage != imagePullPrompt || !strings.Contains(m.imagePullErr, "authentication required") {
		t.Fatalf("stage=%v err=%q, want back at the prompt with the registry error", m.imagePullStage, m.imagePullErr)
	}
}

func TestImageRefHasTag(t *testing.T) {
	cases := map[string]bool{
		"nginx":                      false,
		"nginx:1.25":                 true,
		"linuxserver/radarr":         false,
		"localhost:5000/foo":         false, // the colon is a port, not a tag
		"localhost:5000/foo:1":       true,
		"repo/app@sha256:abcdef0123": true,
	}
	for ref, want := range cases {
		if got := imageRefHasTag(ref); got != want {
			t.Fatalf("imageRefHasTag(%q) = %v, want %v", ref, got, want)
		}
	}
}

func TestGitPickerImportsChosenFileAndRemovesClone(t *testing.T) {
	clone := t.TempDir()
	for _, f := range []string{"a/compose.yml", "b/docker-compose.yaml"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(clone, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, f), []byte("services:\n  app:\n    image: nginx\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	model := testModel()
	model.catalogDir = t.TempDir()

	updated, _ := model.handleComposeGitCloneMsg(composeGitCloneMsg{dir: clone, files: []string{"a/compose.yml", "b/docker-compose.yaml"}})
	m := updated.(Model)
	if m.composeCuratorMode != composeCuratorGitPick || len(m.composeGitFiles) != 2 {
		t.Fatalf("mode=%v files=%v, want the picker with two files", m.composeCuratorMode, m.composeGitFiles)
	}

	updated, _ = m.handleComposeCuratorGitPickKey(tea.KeyMsg{Type: tea.KeyDown})
	updated, cmd := updated.(Model).handleComposeCuratorGitPickKey(tea.KeyMsg{Type: tea.KeyEnter})
	msg := runCmd(t, cmd).(composeCatalogImportMsg)
	if msg.err != nil {
		t.Fatalf("import err = %v", msg.err)
	}
	if !strings.Contains(strings.Join(msg.entry.SourcePaths, ","), "b/docker-compose.yaml") {
		t.Fatalf("entry source paths = %v, want the second file (the one chosen)", msg.entry.SourcePaths)
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Fatalf("clone dir still exists after import (stat err = %v)", err)
	}
}

func TestGitCloneWithNoComposeFilesIsAnError(t *testing.T) {
	clone := t.TempDir()
	updated, _ := testModel().handleComposeGitCloneMsg(composeGitCloneMsg{dir: clone})
	m := updated.(Model)
	if m.composeCuratorErr == "" || m.composeCuratorMode != composeCuratorList {
		t.Fatalf("err=%q mode=%v, want an error back at the list", m.composeCuratorErr, m.composeCuratorMode)
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Fatalf("empty clone dir not removed (stat err = %v)", err)
	}
}

// inspectorModel is a model with container 1 selected and the Inspector
// focused, cursor on the given row.
func inspectorModel(t *testing.T, row int) (Model, *fakeProvider) {
	t.Helper()
	provider := newFakeProvider()
	model := NewModel(provider)
	model.snapshot = provider.snapshot
	model.rows = model.buildRows()
	for i, r := range model.rows {
		if r.container != nil && r.container.ID.ID == "1" {
			model.cursor, model.selectedID, model.selected = i, r.container.ID, r.container
			break
		}
	}
	model.width, model.height = 120, 40
	model.focus = paneInspector
	model.inspectorCursor = row
	return model, provider
}

func limitRow(t *testing.T, m Model, label string) int {
	t.Helper()
	for i, row := range m.inspectorRows() {
		if row.kind == inspectorRowField && row.label == label {
			return i
		}
	}
	t.Fatalf("no %q row in the Inspector", label)
	return -1
}

func TestEditCPULimitFromInspector(t *testing.T) {
	m, provider := inspectorModel(t, 0)
	m.inspectorCursor = limitRow(t, m, "CPU")

	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.overlay != overlayResourceLimit || m.resourceLimitKind != "cpu" {
		t.Fatalf("overlay=%v kind=%q, want the cpu limit editor", m.overlay, m.resourceLimitKind)
	}
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	m = typeInto(t, m, "1.5")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.overlay != overlayNone {
		t.Fatalf("overlay = %v, want closed after apply", m.overlay)
	}
	done := runCmd(t, cmd).(actionDoneMsg)
	if done.err != nil {
		t.Fatalf("apply err = %v", done.err)
	}
	if len(provider.resourceCPUs) != 1 || provider.resourceCPUs[0] != 1_500_000_000 {
		t.Fatalf("resourceCPUs = %v, want [1500000000]", provider.resourceCPUs)
	}
}

func TestEditMemoryLimitParsesSuffix(t *testing.T) {
	m, provider := inspectorModel(t, 0)
	m.inspectorCursor = limitRow(t, m, "Memory")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	m = typeInto(t, m, "512m")
	_, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	runCmd(t, cmd)
	if len(provider.resourceMemories) != 1 || provider.resourceMemories[0] != 512*1024*1024 {
		t.Fatalf("resourceMemories = %v, want [536870912]", provider.resourceMemories)
	}
}

func TestInvalidLimitKeepsEditorOpenWithoutCallingProvider(t *testing.T) {
	m, provider := inspectorModel(t, 0)
	m.inspectorCursor = limitRow(t, m, "CPU")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	m = typeInto(t, m, "lots")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.overlay != overlayResourceLimit || m.resourceLimitErr == "" {
		t.Fatalf("cmd=%v overlay=%v err=%q, want the editor kept open with an error", cmd != nil, m.overlay, m.resourceLimitErr)
	}
	if len(provider.resourceCPUs) != 0 {
		t.Fatalf("provider called with %v for invalid input", provider.resourceCPUs)
	}
}

// ignoresResourceUpdates models a daemon that accepts an update but leaves the
// limits alone (what Docker does for 0 on an in-place update).
type ignoresResourceUpdates struct{ *fakeProvider }

func (ignoresResourceUpdates) UpdateContainerResources(context.Context, domain.ResourceID, int64, int64) error {
	return nil
}

func TestLimitUpdateIgnoredByDaemonIsReported(t *testing.T) {
	provider := newFakeProvider()
	id := domain.ResourceID{Host: "local", ID: "1"}
	ctr := provider.containers["1"]
	ctr.NanoCPUs = 2_000_000_000
	provider.containers["1"] = ctr

	err := applyContainerResources(context.Background(), ignoresResourceUpdates{provider}, id, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "kept") {
		t.Fatalf("err = %v, want a report that the daemon kept the old limits", err)
	}
	if err := applyContainerResources(context.Background(), provider, id, 0, 3_000_000_000); err != nil {
		t.Fatalf("honored update reported as failure: %v", err)
	}
}

func TestImagePullShowsLiveLayerProgressThenClears(t *testing.T) {
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	m, _ = feed(t, m, keyRunes("p"))
	m = typeInto(t, m, "nginx:1.25")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	done := runCmd(t, cmd) // the fake reports one layer update before finishing
	m, _ = feed(t, m, statusPulseTickMsg{})
	if !strings.Contains(m.actionProgressText, "layer1") || !strings.Contains(m.actionProgressText, "50%") {
		t.Fatalf("progress text = %q, want the layer update from the pull", m.actionProgressText)
	}

	m, _ = feed(t, m, done)
	if m.actionProgress != nil || m.actionProgressText != "" {
		t.Fatalf("progress state not cleared after the pull: %v %q", m.actionProgress != nil, m.actionProgressText)
	}
}

type loginCall struct{ host, user, password string }

// loginModel is an image curator on the pull prompt with the keychain seams
// replaced by in-memory fakes, so no test touches a real OS keychain.
func loginModel(t *testing.T, ref string) (Model, *[]loginCall, *[]string) {
	t.Helper()
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	var stored []loginCall
	var forgotten []string
	m.registryLogin = func(string) (string, string, bool) { return "", "", false }
	m.storeRegistryLogin = func(host, user, password string) error {
		stored = append(stored, loginCall{host, user, password})
		return nil
	}
	m.forgetRegistryLogin = func(host string) error { forgotten = append(forgotten, host); return nil }
	m, _ = feed(t, m, keyRunes("p"))
	m = typeInto(t, m, ref)
	return m, &stored, &forgotten
}

func TestRegistryLoginSavedForTheRegistryInTheReference(t *testing.T) {
	m, stored, _ := loginModel(t, "ghcr.io/me/app")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.imagePullStage != imagePullLogin || m.imagePullLoginHost != "ghcr.io" {
		t.Fatalf("stage=%v host=%q, want the login screen for ghcr.io", m.imagePullStage, m.imagePullLoginHost)
	}
	m = typeInto(t, m, "me")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter}) // username -> password
	if m.imagePullLoginField != 1 || len(*stored) != 0 {
		t.Fatalf("field=%d stored=%v, want focus on password and nothing saved yet", m.imagePullLoginField, *stored)
	}
	m = typeInto(t, m, "s3cret")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	if len(*stored) != 1 || (*stored)[0] != (loginCall{"ghcr.io", "me", "s3cret"}) {
		t.Fatalf("stored = %v, want one ghcr.io login", *stored)
	}
	if m.imagePullStage != imagePullPrompt || !strings.Contains(m.imagePullNote, "saved login for ghcr.io") {
		t.Fatalf("stage=%v note=%q, want back at the prompt with a confirmation", m.imagePullStage, m.imagePullNote)
	}
	if m.imagePullLoginPass != "" || m.imagePullLoginUser != "" {
		t.Fatal("credentials left in the model after saving")
	}
}

func TestRegistryLoginDockerHubAliasAndPrefilledUsername(t *testing.T) {
	m, stored, _ := loginModel(t, "nginx")
	m.registryLogin = func(host string) (string, string, bool) { return "olduser", "", host == "docker.io" }
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.imagePullLoginHost != "docker.io" || m.imagePullLoginUser != "olduser" {
		t.Fatalf("host=%q user=%q, want docker.io with the saved username prefilled", m.imagePullLoginHost, m.imagePullLoginUser)
	}
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = typeInto(t, m, "pw")
	feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(*stored) != 1 || (*stored)[0].host != "docker.io" || (*stored)[0].user != "olduser" {
		t.Fatalf("stored = %v, want a docker.io login for olduser", *stored)
	}
}

func TestRegistryLoginBothFieldsEmptyRemovesIt(t *testing.T) {
	m, stored, forgotten := loginModel(t, "ghcr.io/me/app")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(*stored) != 0 || len(*forgotten) != 1 || (*forgotten)[0] != "ghcr.io" {
		t.Fatalf("stored=%v forgotten=%v, want ghcr.io removed and nothing stored", *stored, *forgotten)
	}
	if !strings.Contains(m.imagePullNote, "removed") {
		t.Fatalf("note = %q, want a removal confirmation", m.imagePullNote)
	}
}

func TestRegistryLoginRejectsPasswordWithoutUsernameAndKeychainErrors(t *testing.T) {
	m, stored, _ := loginModel(t, "ghcr.io/me/app")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = typeInto(t, m, "pw")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.imagePullStage != imagePullLogin || m.imagePullErr == "" || len(*stored) != 0 {
		t.Fatalf("stage=%v err=%q stored=%v, want the login screen kept open with an error", m.imagePullStage, m.imagePullErr, *stored)
	}

	m.imagePullLoginUser = "me"
	m.storeRegistryLogin = func(string, string, string) error { return errors.New("no secret service") }
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.imagePullStage != imagePullLogin || !strings.Contains(m.imagePullErr, "no secret service") {
		t.Fatalf("stage=%v err=%q, want the keychain error shown without leaving the screen", m.imagePullStage, m.imagePullErr)
	}
}

func TestRegistryLoginNeedsAReferenceAndEscReturns(t *testing.T) {
	m, _, _ := loginModel(t, "")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.imagePullStage != imagePullPrompt || m.imagePullErr == "" {
		t.Fatalf("stage=%v err=%q, want an error asking for an image first", m.imagePullStage, m.imagePullErr)
	}
	m = typeInto(t, m, "ghcr.io/x/y")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	m = typeInto(t, m, "half")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.imagePullStage != imagePullPrompt || m.imagePullLoginUser != "" {
		t.Fatalf("stage=%v user=%q, want back at the prompt with the draft credentials discarded", m.imagePullStage, m.imagePullLoginUser)
	}
}

func TestTagListingUsesTheSavedLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "me" || pass != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"tags":["1","2"]}`))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	m := testModel()
	m.registryLogin = func(h string) (string, string, bool) { return "me", "secret", h == host }
	msg := runCmd(t, m.listImageTagsCmd(host+"/team/app")).(imageTagsMsg)
	if msg.err != nil || strings.Join(msg.tags, ",") != "1,2" {
		t.Fatalf("tags=%v err=%v, want [1 2] fetched with the saved login", msg.tags, msg.err)
	}
}

func selectedKeys(set map[string]bool) string {
	var keys []string
	for k, v := range set {
		if v {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func TestSelectAllUnusedNetworks(t *testing.T) {
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })
	m.networkItems = []domain.Network{
		{ID: "bridge-id", Name: "bridge"},
		{ID: "a", Name: "a"},
		{ID: "b", Name: "b", Containers: 2},
		{ID: "c", Name: "c"},
	}
	m.networkSelected = map[string]bool{}
	m, _ = feed(t, m, keyRunes("a"))
	if got := selectedKeys(m.networkSelected); got != "a,c" {
		t.Fatalf("selected = %q, want only the unused, non-built-in networks a,c", got)
	}
	m, _ = feed(t, m, keyRunes("a"))
	if got := selectedKeys(m.networkSelected); got != "" {
		t.Fatalf("selected after a second a = %q, want cleared", got)
	}
}

func TestSelectAllUnusedVolumes(t *testing.T) {
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openVolumeCuration() })
	m.volumeItems = []domain.Volume{{Name: "keep", InUse: true}, {Name: "old1"}, {Name: "old2"}}
	m.volumeSelected = map[string]bool{"old1": true}
	m, _ = feed(t, m, keyRunes("a"))
	if got := selectedKeys(m.volumeSelected); got != "old1,old2" {
		t.Fatalf("selected = %q, want old1,old2 (a completes a partial selection)", got)
	}
}

func TestSelectAllUnusedImages(t *testing.T) {
	m, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	m.imageItems = []domain.Image{
		{ID: domain.ResourceID{ID: "used"}, Containers: 1},
		{ID: domain.ResourceID{ID: "free1"}},
		{ID: domain.ResourceID{ID: "free2"}},
	}
	m.imageSelected = map[string]bool{}
	m, _ = feed(t, m, keyRunes("a"))
	if got := selectedKeys(m.imageSelected); got != "free1,free2" {
		t.Fatalf("selected = %q, want free1,free2", got)
	}
}

func TestBuildNetworkSpecValidation(t *testing.T) {
	cases := []struct {
		name, subnet, gateway string
		ok                    bool
	}{
		{"app", "", "", true},
		{"app", "172.30.0.0/24", "", true},
		{"app", "172.30.0.0/24", "172.30.0.1", true},
		{"app", "fd00::/64", "fd00::1", true},
		{"", "", "", false},
		{"app", "172.30.0.0", "", false},            // not CIDR
		{"app", "", "172.30.0.1", false},            // gateway without subnet
		{"app", "172.30.0.0/24", "10.0.0.1", false}, // gateway outside subnet
		{"app", "172.30.0.0/24", "nope", false},
	}
	for _, c := range cases {
		_, err := buildNetworkSpec(c.name, c.subnet, c.gateway)
		if (err == nil) != c.ok {
			t.Fatalf("buildNetworkSpec(%q,%q,%q) err = %v, want ok=%v", c.name, c.subnet, c.gateway, err, c.ok)
		}
	}
}

func TestNetworkCreateFormSendsSubnetAndGateway(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })
	m, _ = feed(t, m, keyRunes("N"))
	m = typeInto(t, m, "lan")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = typeInto(t, m, "172.30.0.0/24")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = typeInto(t, m, "172.30.0.1")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = settle(t, m, cmd)

	want := app.NetworkSpec{Name: "lan", Subnet: "172.30.0.0/24", Gateway: "172.30.0.1"}
	if len(provider.createdNetworkSpecs) != 1 || provider.createdNetworkSpecs[0] != want {
		t.Fatalf("specs = %+v, want [%+v]", provider.createdNetworkSpecs, want)
	}
	if m.networkSubnetDraft != "" || m.networkGatewayDraft != "" {
		t.Fatal("subnet/gateway drafts left over after a successful create")
	}
}

func TestNetworkCreateFormRejectsBadSubnetWithoutCallingProvider(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })
	m, _ = feed(t, m, keyRunes("N"))
	m = typeInto(t, m, "lan")
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = typeInto(t, m, "not-a-cidr")
	m, cmd := feed(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !m.networkCreating || !strings.Contains(m.networkError, "CIDR") || len(provider.createdNetworkSpecs) != 0 {
		t.Fatalf("cmd=%v creating=%v err=%q specs=%v, want the form kept open with a CIDR error",
			cmd != nil, m.networkCreating, m.networkError, provider.createdNetworkSpecs)
	}
}

func TestLayerCommandTidiesDockerHistoryNoise(t *testing.T) {
	cases := map[string]string{
		`/bin/sh -c #(nop)  CMD ["nginx" "-g" "daemon off;"]`: `CMD ["nginx" "-g" "daemon off;"]`,
		`/bin/sh -c apt-get update   && apt-get install -y x`: `RUN apt-get update && apt-get install -y x`,
		`COPY app /usr/local/bin/app # buildkit`:              `COPY app /usr/local/bin/app # buildkit`,
		"":                                                    "",
	}
	for in, want := range cases {
		if got := layerCommand(in); got != want {
			t.Fatalf("layerCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImageDetailShowsLayerHistoryForTheHighlightedImage(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	provider.imageHistory = []domain.ImageLayer{
		{ID: "l2", CreatedBy: "/bin/sh -c #(nop)  CMD [\"/run\"]", Created: time.Unix(1_700_000_000, 0)},
		{ID: "l1", CreatedBy: "/bin/sh -c apk add curl", Created: time.Unix(1_690_000_000, 0), Size: 6 << 20},
	}
	m.imageItems = []domain.Image{
		{ID: domain.ResourceID{ID: "sha256:aaa111"}, RepoTags: []string{"first:1"}},
		{ID: domain.ResourceID{ID: "sha256:bbb222"}, RepoTags: []string{"second:2"}, Size: 10 << 20, Containers: 1},
	}
	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := feed(t, m, keyRunes("i"))
	if !m.imageDetailOpen || !m.imageDetailLoading || m.imageDetailRef != "sha256:bbb222" {
		t.Fatalf("open=%v loading=%v ref=%q, want details loading for the second image", m.imageDetailOpen, m.imageDetailLoading, m.imageDetailRef)
	}
	m, _ = settle(t, m, cmd)
	if len(provider.historyRefs) != 1 || provider.historyRefs[0] != "sha256:bbb222" {
		t.Fatalf("history requested for %v, want the highlighted image's ID", provider.historyRefs)
	}
	if m.imageDetailLoading || len(m.imageDetailLayers) != 2 {
		t.Fatalf("loading=%v layers=%d, want 2 layers loaded", m.imageDetailLoading, len(m.imageDetailLayers))
	}

	view := ansi.Strip(m.View())
	for _, want := range []string{"second:2", "CMD [\"/run\"]", "RUN apk add curl", "used by 1 container"} {
		if !strings.Contains(view, want) {
			t.Fatalf("details view is missing %q:\n%s", want, view)
		}
	}

	m, _ = feed(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.imageDetailOpen || m.overlay != overlayImageCuration {
		t.Fatalf("open=%v overlay=%v, want back at the image list, not closed entirely", m.imageDetailOpen, m.overlay)
	}
}

func TestImageDetailIgnoresStaleReplyAndShowsErrors(t *testing.T) {
	m, provider := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	m.imageItems = []domain.Image{{ID: domain.ResourceID{ID: "sha256:aaa111"}, RepoTags: []string{"first:1"}}}
	m, _ = feed(t, m, keyRunes("i"))

	stale, _ := feed(t, m, imageHistoryMsg{ref: "sha256:other", layers: []domain.ImageLayer{{ID: "x"}}})
	if len(stale.imageDetailLayers) != 0 || !stale.imageDetailLoading {
		t.Fatal("a reply for a different image was applied")
	}

	provider.imageHistoryErr = errors.New("no such image")
	m, cmd := feed(t, m, keyRunes("i")) // still in details: i closes it
	if cmd != nil || m.imageDetailOpen {
		t.Fatalf("i inside details: cmd=%v open=%v, want it to close", cmd != nil, m.imageDetailOpen)
	}
	m, cmd = feed(t, m, keyRunes("i"))
	m, _ = settle(t, m, cmd)
	if !strings.Contains(m.imageDetailErr, "no such image") || m.imageDetailLoading {
		t.Fatalf("err=%q loading=%v, want the error shown and loading finished", m.imageDetailErr, m.imageDetailLoading)
	}
}

func TestSpaceOnAnInUseRowSaysWhyItCannotBeSelected(t *testing.T) {
	space := tea.KeyMsg{Type: tea.KeySpace}

	n, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openNetworkCuration() })
	n.networkItems = []domain.Network{{ID: "b", Name: "bridge"}}
	n.networkSelected = map[string]bool{}
	n, _ = feed(t, n, space)
	if len(n.networkSelected) != 0 || !strings.Contains(n.networkResult, "can't be selected") {
		t.Fatalf("network: selected=%v result=%q, want nothing selected and an explanation", n.networkSelected, n.networkResult)
	}

	v, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openVolumeCuration() })
	v.volumeItems = []domain.Volume{{Name: "data", InUse: true}}
	v.volumeSelected = map[string]bool{}
	v, _ = feed(t, v, space)
	if len(v.volumeSelected) != 0 || !strings.Contains(v.volumeResult, "data can't be selected") {
		t.Fatalf("volume: selected=%v result=%q", v.volumeSelected, v.volumeResult)
	}

	i, _ := openCurator(t, func(m Model) (tea.Model, tea.Cmd) { return m.openImageCuration() })
	i.imageItems = []domain.Image{{ID: domain.ResourceID{ID: "x"}, RepoTags: []string{"app:1"}, Containers: 1}}
	i.imageSelected = map[string]bool{}
	i, _ = feed(t, i, space)
	if len(i.imageSelected) != 0 || !strings.Contains(i.imageResult, "app:1 can't be selected") {
		t.Fatalf("image: selected=%v result=%q", i.imageSelected, i.imageResult)
	}
}

func TestDockerHubRateLimitErrorPointsAtLogin(t *testing.T) {
	raw := errors.New("toomanyrequests: You have reached your unauthenticated pull rate limit")
	got := friendlyDockerError(raw)
	if !strings.Contains(got, "Ctrl+L") || !strings.Contains(got, "toomanyrequests") {
		t.Fatalf("friendlyDockerError = %q, want the login hint and the registry's own text", got)
	}
}
