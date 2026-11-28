package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
)

type recordedRequest struct {
	method       string
	path         string
	body         map[string]any
	registryAuth string
}

// fakeDaemon answers /_ping (so API negotiation succeeds) and records every
// other request, returning an empty 200/201 JSON object. The real Docker
// client talks to it, so these tests pin the exact wire requests the new
// provider methods send without needing a live daemon.
func fakeDaemon(t *testing.T, replies ...map[string]string) (*LocalProvider, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.45")
			w.WriteHeader(http.StatusOK)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		rec := recordedRequest{method: r.Method, path: r.URL.Path, registryAuth: r.Header.Get("X-Registry-Auth")}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rec.body)
		}
		mu.Lock()
		got = append(got, rec)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		for suffix, body := range replies0(replies) {
			if strings.HasSuffix(r.URL.Path, suffix) {
				_, _ = w.Write([]byte(body))
				return
			}
		}
		if strings.HasSuffix(r.URL.Path, "/history") {
			_, _ = w.Write([]byte(`[{"Id":"sha256:l2","Created":1700000000,"CreatedBy":"CMD [\"/run\"]","Size":0},{"Id":"<missing>","Created":1690000000,"CreatedBy":"ADD rootfs /","Size":8388608}]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	for _, key := range []string{"DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_API_VERSION"} {
		t.Setenv(key, "")
	}
	p, err := NewProvider("test", "test", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p, func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), got...)
	}
}

// replies0 flattens fakeDaemon's optional reply maps (path suffix -> JSON body).
func replies0(replies []map[string]string) map[string]string {
	out := map[string]string{}
	for _, r := range replies {
		for k, v := range r {
			out[k] = v
		}
	}
	return out
}

func lastRequest(t *testing.T, requests func() []recordedRequest) recordedRequest {
	t.Helper()
	all := requests()
	if len(all) == 0 {
		t.Fatal("no request reached the daemon")
	}
	return all[len(all)-1]
}

func TestCreateVolumeSendsName(t *testing.T) {
	p, requests := fakeDaemon(t)
	if err := p.CreateVolume(context.Background(), "data-vol"); err != nil {
		t.Fatal(err)
	}
	req := lastRequest(t, requests)
	if req.method != http.MethodPost || !strings.HasSuffix(req.path, "/volumes/create") || req.body["Name"] != "data-vol" {
		t.Fatalf("request = %+v, want POST /volumes/create with Name=data-vol", req)
	}
}

func TestCreateNetworkSendsName(t *testing.T) {
	p, requests := fakeDaemon(t)
	if err := p.CreateNetwork(context.Background(), app.NetworkSpec{Name: "app-net"}); err != nil {
		t.Fatal(err)
	}
	req := lastRequest(t, requests)
	if req.method != http.MethodPost || !strings.HasSuffix(req.path, "/networks/create") || req.body["Name"] != "app-net" {
		t.Fatalf("request = %+v, want POST /networks/create with Name=app-net", req)
	}
}

func TestCreateNetworkSendsSubnetAndGatewayAsIPAM(t *testing.T) {
	p, requests := fakeDaemon(t)
	spec := app.NetworkSpec{Name: "lan", Subnet: "172.30.0.0/24", Gateway: "172.30.0.1"}
	if err := p.CreateNetwork(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	ipam, _ := lastRequest(t, requests).body["IPAM"].(map[string]any)
	configs, _ := ipam["Config"].([]any)
	if len(configs) != 1 {
		t.Fatalf("IPAM = %v, want one config entry", ipam)
	}
	cfg := configs[0].(map[string]any)
	if cfg["Subnet"] != "172.30.0.0/24" || cfg["Gateway"] != "172.30.0.1" {
		t.Fatalf("IPAM config = %v, want the subnet and gateway", cfg)
	}

	if err := p.CreateNetwork(context.Background(), app.NetworkSpec{Name: "plain"}); err != nil {
		t.Fatal(err)
	}
	if ipam := lastRequest(t, requests).body["IPAM"]; ipam != nil {
		t.Fatalf("a name-only network sent IPAM settings %v; Docker should pick its own", ipam)
	}
}

func TestUpdateRestartPolicySendsPolicy(t *testing.T) {
	p, requests := fakeDaemon(t)
	id := domain.ResourceID{Host: "test", ID: "abc123"}
	if err := p.UpdateRestartPolicy(context.Background(), id, "on-failure", 3); err != nil {
		t.Fatal(err)
	}
	req := lastRequest(t, requests)
	if req.method != http.MethodPost || !strings.HasSuffix(req.path, "/containers/abc123/update") {
		t.Fatalf("request = %+v, want POST /containers/abc123/update", req)
	}
	policy, _ := req.body["RestartPolicy"].(map[string]any)
	if policy["Name"] != "on-failure" || policy["MaximumRetryCount"] != float64(3) {
		t.Fatalf("RestartPolicy = %v, want on-failure with 3 retries", policy)
	}
}

func TestUpdateContainerResourcesSendsLimits(t *testing.T) {
	p, requests := fakeDaemon(t)
	id := domain.ResourceID{Host: "test", ID: "abc123"}
	if err := p.UpdateContainerResources(context.Background(), id, 512*1024*1024, 1_500_000_000); err != nil {
		t.Fatal(err)
	}
	req := lastRequest(t, requests)
	if req.method != http.MethodPost || !strings.HasSuffix(req.path, "/containers/abc123/update") {
		t.Fatalf("request = %+v, want POST /containers/abc123/update", req)
	}
	if req.body["Memory"] != float64(512*1024*1024) || req.body["NanoCpus"] != float64(1_500_000_000) {
		t.Fatalf("body = %v, want Memory=536870912 NanoCpus=1500000000", req.body)
	}
}

func decodeRegistryAuth(t *testing.T, header string) map[string]string {
	t.Helper()
	raw, err := base64.URLEncoding.DecodeString(header)
	if err != nil {
		t.Fatalf("X-Registry-Auth %q is not base64url: %v", header, err)
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("X-Registry-Auth is not JSON: %v", err)
	}
	return out
}

func TestPullSendsSavedLoginForThatRegistryOnly(t *testing.T) {
	p, requests := fakeDaemon(t)
	var asked []string
	p.RegistryLogin = func(host string) (string, string, bool) {
		asked = append(asked, host)
		return "me", "secret", host == "ghcr.io" || host == "docker.io"
	}

	if err := p.PullImage(context.Background(), "ghcr.io/me/app:1", nil); err != nil {
		t.Fatal(err)
	}
	auth := decodeRegistryAuth(t, lastRequest(t, requests).registryAuth)
	if auth["username"] != "me" || auth["password"] != "secret" || auth["serveraddress"] != "ghcr.io" {
		t.Fatalf("auth = %v, want me/secret for ghcr.io", auth)
	}

	if err := p.PullImage(context.Background(), "nginx:1.25", nil); err != nil {
		t.Fatal(err)
	}
	if got := decodeRegistryAuth(t, lastRequest(t, requests).registryAuth)["serveraddress"]; got != "https://index.docker.io/v1/" {
		t.Fatalf("Docker Hub serveraddress = %q, want the index URL", got)
	}

	if err := p.PullImage(context.Background(), "quay.io/team/app", nil); err != nil {
		t.Fatal(err)
	}
	if got := lastRequest(t, requests).registryAuth; got != "" {
		t.Fatalf("X-Registry-Auth = %q for a registry with no saved login, want none", got)
	}
	if strings.Join(asked, ",") != "ghcr.io,docker.io,quay.io" {
		t.Fatalf("login lookups = %v, want one per pull keyed by registry host", asked)
	}
}

func TestPullWithoutLoginHookSendsNoAuth(t *testing.T) {
	p, requests := fakeDaemon(t)
	if err := p.PullImage(context.Background(), "ghcr.io/me/app:1", nil); err != nil {
		t.Fatal(err)
	}
	if got := lastRequest(t, requests).registryAuth; got != "" {
		t.Fatalf("X-Registry-Auth = %q, want none", got)
	}
}

func TestImageHistoryMapsLayers(t *testing.T) {
	p, requests := fakeDaemon(t)
	layers, err := p.ImageHistory(context.Background(), "sha256:abc")
	if err != nil {
		t.Fatal(err)
	}
	req := lastRequest(t, requests)
	if req.method != http.MethodGet || !strings.HasSuffix(req.path, "/images/sha256:abc/history") {
		t.Fatalf("request = %+v, want GET /images/sha256:abc/history", req)
	}
	if len(layers) != 2 || layers[0].CreatedBy != `CMD ["/run"]` || layers[1].Size != 8388608 || layers[0].Created.Unix() != 1700000000 {
		t.Fatalf("layers = %+v, want both entries mapped in order with size and time", layers)
	}
}

func TestRaisingMemoryAboveSwapMovesSwapToo(t *testing.T) {
	const mib = 1 << 20
	id := domain.ResourceID{Host: "test", ID: "abc123"}
	cases := []struct {
		name     string
		hostCfg  string
		memory   int64
		wantSwap float64
	}{
		{"default 2x swap, raised above it", `{"HostConfig":{"Memory":268435456,"MemorySwap":536870912}}`, 1024 * mib, 2048 * mib},
		{"swap disabled stays disabled", `{"HostConfig":{"Memory":268435456,"MemorySwap":268435456}}`, 1024 * mib, 1024 * mib},
		{"raised but still under swap leaves swap alone", `{"HostConfig":{"Memory":268435456,"MemorySwap":536870912}}`, 400 * mib, 0},
		{"unlimited swap leaves swap alone", `{"HostConfig":{"Memory":268435456,"MemorySwap":-1}}`, 1024 * mib, 0},
		{"no existing limits leaves swap alone", `{"HostConfig":{}}`, 1024 * mib, 0},
	}
	for _, c := range cases {
		p, requests := fakeDaemon(t, map[string]string{"/containers/abc123/json": c.hostCfg})
		if err := p.UpdateContainerResources(context.Background(), id, c.memory, 0); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		body := lastRequest(t, requests).body
		if body["Memory"] != float64(c.memory) || body["MemorySwap"] != c.wantSwap {
			t.Fatalf("%s: Memory=%v MemorySwap=%v, want %d and %v", c.name, body["Memory"], body["MemorySwap"], c.memory, c.wantSwap)
		}
	}
}

func TestClearingMemoryDoesNotInspectOrTouchSwap(t *testing.T) {
	p, requests := fakeDaemon(t)
	if err := p.UpdateContainerResources(context.Background(), domain.ResourceID{ID: "abc123"}, 0, 0); err != nil {
		t.Fatal(err)
	}
	all := requests()
	if len(all) != 1 || !strings.HasSuffix(all[0].path, "/update") || all[0].body["MemorySwap"] != float64(0) {
		t.Fatalf("requests = %+v, want a single update with no swap change", all)
	}
}
