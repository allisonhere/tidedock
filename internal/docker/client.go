package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	networktypes "github.com/docker/docker/api/types/network"
	registrytypes "github.com/docker/docker/api/types/registry"
	volumetypes "github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/jsonmessage"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
)

type LocalProvider struct {
	host domain.Host
	cli  *client.Client

	// RegistryLogin, when set, supplies saved credentials for a registry host
	// (registry.LoginHost form); PullImage sends them to the daemon so private
	// images pull. Nil means anonymous pulls only.
	RegistryLogin func(host string) (user, password string, ok bool)

	cpuMu   sync.Mutex
	cpuPrev map[string]cpuSample
}

func NewLocalProvider() (*LocalProvider, error) {
	return NewProvider("local", "local", "")
}

func NewProvider(id, name, dockerHost string) (*LocalProvider, error) {
	// FromEnv must stay first so the Docker TLS/CA/cert and API-version env
	// vars (DOCKER_TLS_VERIFY, DOCKER_CERT_PATH, DOCKER_API_VERSION) are
	// honored. An explicit host is appended after, so it still wins over
	// DOCKER_HOST without discarding that TLS configuration.
	opts := []client.Opt{client.FromEnv, client.WithAPIVersionNegotiation()}
	if dockerHost != "" {
		opts = append(opts, client.WithHost(dockerHost))
	}
	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = "local"
	}
	if name == "" {
		name = id
	}
	return &LocalProvider{host: domain.Host{ID: domain.HostID(id), Name: name}, cli: cli}, nil
}

func (p *LocalProvider) Host() domain.Host { return p.host }

func (p *LocalProvider) DockerEndpoint() string { return p.cli.DaemonHost() }

func (p *LocalProvider) Ping(ctx context.Context) error {
	_, err := p.cli.Ping(ctx)
	return err
}

// ServerVersion reports the connected daemon's version and negotiated API
// version — not part of the app.Provider interface (no UI caller needs it
// today), but useful diagnostic detail for cmd/whatthedock's doctor
// command, which talks to LocalProvider directly rather than through the
// generic interface for exactly this kind of extra detail.
func (p *LocalProvider) ServerVersion(ctx context.Context) (version, apiVersion string, err error) {
	v, err := p.cli.ServerVersion(ctx)
	if err != nil {
		return "", "", err
	}
	return v.Version, v.APIVersion, nil
}

func (p *LocalProvider) Snapshot(ctx context.Context) (domain.Snapshot, error) {
	items, err := p.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return domain.Snapshot{Host: p.host, Refreshed: time.Now()}, err
	}
	containers := make([]domain.Container, 0, len(items))
	for _, item := range items {
		containers = append(containers, FromSummary(p.host.ID, item))
	}
	return domain.BuildSnapshot(p.host, containers, time.Now()), nil
}

func (p *LocalProvider) Events(ctx context.Context) (<-chan domain.ContainerEvent, error) {
	msgs, errs := p.cli.Events(ctx, events.ListOptions{
		Filters: filters.NewArgs(filters.Arg("type", string(events.ContainerEventType))),
	})
	out := make(chan domain.ContainerEvent)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case err, ok := <-errs:
				if !ok || err != nil {
					return
				}
			case msg, ok := <-msgs:
				if !ok {
					return
				}
				select {
				case out <- FromEventMessage(p.host.ID, msg):
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (p *LocalProvider) Container(ctx context.Context, id domain.ResourceID) (domain.Container, error) {
	inspect, err := p.cli.ContainerInspect(ctx, id.ID)
	if err != nil {
		return domain.Container{}, err
	}
	ctr := FromInspect(p.host.ID, inspect)
	if inspect.Image != "" {
		// Best-effort: a container's own inspect has no RepoDigests of its
		// own (only its content-addressed image ID) — Paste's "image digest
		// if available" needs the image's, so this is a second lookup.
		// Never fails the container inspect itself if the image lookup
		// doesn't work out (image since removed, digest never pulled, etc).
		if imageInspect, err := p.cli.ImageInspect(ctx, inspect.Image); err == nil && len(imageInspect.RepoDigests) > 0 {
			ctr.ImageDigest = imageInspect.RepoDigests[0]
		}
	}
	return ctr, nil
}

func (p *LocalProvider) ContainerStats(ctx context.Context, id domain.ResourceID) (domain.ContainerStats, error) {
	reader, err := p.cli.ContainerStatsOneShot(ctx, id.ID)
	if err != nil {
		return domain.ContainerStats{}, err
	}
	defer reader.Body.Close()
	var stats container.StatsResponse
	if err := json.NewDecoder(reader.Body).Decode(&stats); err != nil {
		return domain.ContainerStats{}, err
	}
	p.primeCPU(id.ID, &stats, time.Now())
	return FromStats(p.host.ID, id.ID, stats), nil
}

// minCPUSampleGap is the shortest interval between two CPU samples worth
// differencing. Concurrent pollers (the selected-container loop and the
// dashboard fan-out) can hit the same container within microseconds of each
// other; a delta over that window is mostly noise, so such a sample is
// computed against the older baseline instead of replacing it.
const minCPUSampleGap = 500 * time.Millisecond

// cpuSampleTTL drops baselines for containers nobody has polled lately (and
// for containers that no longer exist) so cpuPrev can't grow without bound.
const cpuSampleTTL = time.Minute

type cpuSample struct {
	total, system uint64
	at            time.Time
}

// primeCPU fills stats.PreCPUStats from the previous poll of the same
// container. A one-shot stats response carries no precpu_stats (Docker only
// primes them when it waits for a second sample), so without this cpuPercent
// would divide the container's lifetime CPU time by the host's uptime — a
// lifetime average that never reflects current load. The first poll of a
// container has no baseline and reports 0 rather than that average.
func (p *LocalProvider) primeCPU(id string, stats *container.StatsResponse, now time.Time) {
	if stats.PreCPUStats.CPUUsage.TotalUsage != 0 || stats.PreCPUStats.SystemUsage != 0 {
		return // the daemon already supplied a baseline
	}
	p.cpuMu.Lock()
	defer p.cpuMu.Unlock()
	if p.cpuPrev == nil {
		p.cpuPrev = map[string]cpuSample{}
	}
	for key, sample := range p.cpuPrev {
		if now.Sub(sample.at) > cpuSampleTTL {
			delete(p.cpuPrev, key)
		}
	}
	prev, ok := p.cpuPrev[id]
	if ok {
		stats.PreCPUStats.CPUUsage.TotalUsage = prev.total
		stats.PreCPUStats.SystemUsage = prev.system
	} else {
		stats.PreCPUStats.CPUUsage.TotalUsage = stats.CPUStats.CPUUsage.TotalUsage
		stats.PreCPUStats.SystemUsage = stats.CPUStats.SystemUsage
	}
	if !ok || now.Sub(prev.at) >= minCPUSampleGap {
		p.cpuPrev[id] = cpuSample{total: stats.CPUStats.CPUUsage.TotalUsage, system: stats.CPUStats.SystemUsage, at: now}
	}
}

// Logs returns the container's log stream as plain text lines. Docker frames
// a non-TTY container's logs in a multiplexed stdout/stderr protocol whose
// 8-byte headers contain arbitrary length bytes (including '\n'), so the
// stream is demultiplexed here with stdcopy rather than guessed at per line
// by callers. TTY containers are not framed and pass through untouched.
func (p *LocalProvider) Logs(ctx context.Context, id domain.ResourceID, options app.LogOptions) (io.ReadCloser, error) {
	tail := options.Tail
	if tail == "" {
		tail = "200"
	}
	inspect, err := p.cli.ContainerInspect(ctx, id.ID)
	if err != nil {
		return nil, err
	}
	stream, err := p.cli.ContainerLogs(ctx, id.ID, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     options.Follow,
		Tail:       tail,
		Timestamps: true,
	})
	if err != nil {
		return nil, err
	}
	if inspect.Config != nil && inspect.Config.Tty {
		return stream, nil
	}
	pr, pw := io.Pipe()
	go func() {
		_, copyErr := stdcopy.StdCopy(pw, pw, stream)
		_ = stream.Close()
		_ = pw.CloseWithError(copyErr) // nil copyErr closes with io.EOF
	}()
	return &demuxedLogs{Reader: pr, pipe: pr, source: stream}, nil
}

// demuxedLogs closes both ends of the demultiplexing pipe: closing the
// source unblocks a StdCopy stuck reading from Docker, and closing the pipe
// reader unblocks one stuck writing to a consumer that has gone away.
type demuxedLogs struct {
	io.Reader
	pipe   *io.PipeReader
	source io.Closer
}

func (d *demuxedLogs) Close() error {
	_ = d.pipe.Close()
	return d.source.Close()
}

func (p *LocalProvider) CreateContainer(ctx context.Context, spec app.ContainerCreateSpec) (domain.ResourceID, error) {
	exposedPorts, portBindings, err := createPortBindings(spec.Ports, spec.ExposedPorts)
	if err != nil {
		return domain.ResourceID{}, err
	}
	var healthcheck *container.HealthConfig
	if spec.Healthcheck != nil {
		healthcheck = &container.HealthConfig{
			Test:        spec.Healthcheck.Test,
			Interval:    spec.Healthcheck.Interval,
			Timeout:     spec.Healthcheck.Timeout,
			Retries:     spec.Healthcheck.Retries,
			StartPeriod: spec.Healthcheck.StartPeriod,
		}
	}
	resp, err := p.cli.ContainerCreate(ctx,
		&container.Config{
			Hostname:     spec.Hostname,
			Image:        spec.Image,
			Cmd:          spec.Command,
			Entrypoint:   spec.Entrypoint,
			Env:          spec.Env,
			ExposedPorts: exposedPorts,
			Labels:       spec.Labels,
			WorkingDir:   spec.WorkingDir,
			User:         spec.User,
			StopSignal:   spec.StopSignal,
			StopTimeout:  spec.StopTimeout,
			Healthcheck:  healthcheck,
		},
		&container.HostConfig{
			NetworkMode:    container.NetworkMode(spec.NetworkMode),
			PortBindings:   portBindings,
			Mounts:         createMounts(spec.Mounts),
			Tmpfs:          spec.Tmpfs,
			RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyMode(spec.RestartPolicy), MaximumRetryCount: spec.RestartMaxRetries},
			Privileged:     spec.Privileged,
			CapAdd:         spec.CapAdd,
			CapDrop:        spec.CapDrop,
			DNS:            spec.DNS,
			DNSSearch:      spec.DNSSearch,
			ReadonlyRootfs: spec.ReadonlyRootfs,
			SecurityOpt:    spec.SecurityOpt,
			LogConfig:      container.LogConfig{Type: spec.LogDriver, Config: spec.LogOptions},
			Resources: container.Resources{
				Memory:   spec.MemoryBytes,
				NanoCPUs: spec.NanoCPUs,
				Devices:  createDevices(spec.Devices),
			},
		},
		createNetworkingConfig(spec.Networks, spec.NetworkMode),
		nil,
		spec.Name,
	)
	if err != nil {
		return domain.ResourceID{}, err
	}
	id := domain.ResourceID{Host: p.host.ID, ID: resp.ID}
	if spec.Start {
		if err := p.cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
			// A container that exists but never started (the common case:
			// a port already bound by something else) is pure clutter —
			// it can't be selected/used for anything, and its name blocks
			// retrying with the same one until it's removed by hand. Best-
			// effort cleanup with the original start error, not the
			// removal outcome: if this also fails, the start error is
			// still what the user needs to see and act on.
			_ = p.cli.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
			return domain.ResourceID{}, err
		}
	}
	return id, nil
}

func (p *LocalProvider) RenameContainer(ctx context.Context, id domain.ResourceID, name string) error {
	return p.cli.ContainerRename(ctx, id.ID, name)
}

func createPortBindings(bindings []app.PortBinding, exposedOnly []app.ExposedPort) (nat.PortSet, nat.PortMap, error) {
	exposed := nat.PortSet{}
	ports := nat.PortMap{}
	for _, binding := range bindings {
		protocol := strings.TrimSpace(binding.Protocol)
		if protocol == "" {
			protocol = "tcp"
		}
		port := nat.Port(fmt.Sprintf("%d/%s", binding.ContainerPort, protocol))
		exposed[port] = struct{}{}
		host := nat.PortBinding{HostPort: fmt.Sprintf("%d", binding.HostPort)}
		if strings.TrimSpace(binding.HostIP) != "" {
			host.HostIP = strings.TrimSpace(binding.HostIP)
		}
		ports[port] = append(ports[port], host)
	}
	for _, expose := range exposedOnly {
		protocol := strings.TrimSpace(expose.Protocol)
		if protocol == "" {
			protocol = "tcp"
		}
		exposed[nat.Port(fmt.Sprintf("%d/%s", expose.ContainerPort, protocol))] = struct{}{}
	}
	return exposed, ports, nil
}

// createMounts converts spec.Mounts to Docker mount points. binding.Type,
// when set, is authoritative (see app.MountBinding's doc comment); the
// absolute-path heuristic only covers the older callers that never set it.
func createMounts(bindings []app.MountBinding) []mount.Mount {
	mounts := make([]mount.Mount, 0, len(bindings))
	for _, binding := range bindings {
		mountType := mount.Type(binding.Type)
		if mountType == "" {
			mountType = mount.TypeVolume
			if filepath.IsAbs(binding.Source) {
				mountType = mount.TypeBind
			}
		}
		mounts = append(mounts, mount.Mount{
			Type:     mountType,
			Source:   binding.Source,
			Target:   binding.Destination,
			ReadOnly: binding.ReadOnly,
		})
	}
	return mounts
}

func createDevices(devices []domain.Device) []container.DeviceMapping {
	if len(devices) == 0 {
		return nil
	}
	out := make([]container.DeviceMapping, 0, len(devices))
	for _, d := range devices {
		out = append(out, container.DeviceMapping{
			PathOnHost:        d.PathOnHost,
			PathInContainer:   d.PathInContainer,
			CgroupPermissions: d.CgroupPermissions,
		})
	}
	return out
}

// createNetworkingConfig builds the *network.NetworkingConfig ContainerCreate
// needs to actually attach non-default networks (and their aliases) at
// create time — previously always nil, so a create never attached anything
// but the implicit default bridge network. nil for zero networks (the
// common, pre-existing case) rather than an empty-but-non-nil map, matching
// what every caller that never sets spec.Networks already implicitly relied
// on. Also nil when networkMode is set ("host"/"none"): Docker rejects
// combining an explicit network mode with an endpoint attachment.
func createNetworkingConfig(networks []app.NetworkAttachment, networkMode string) *networktypes.NetworkingConfig {
	if networkMode != "" || len(networks) == 0 {
		return nil
	}
	endpoints := make(map[string]*networktypes.EndpointSettings, len(networks))
	for _, n := range networks {
		endpoints[n.Name] = &networktypes.EndpointSettings{Aliases: append([]string(nil), n.Aliases...)}
	}
	return &networktypes.NetworkingConfig{EndpointsConfig: endpoints}
}

func FromStats(host domain.HostID, containerID string, stats container.StatsResponse) domain.ContainerStats {
	networkRx, networkTx := uint64(0), uint64(0)
	for _, network := range stats.Networks {
		networkRx += network.RxBytes
		networkTx += network.TxBytes
	}
	blockRead, blockWrite := blockIO(stats.BlkioStats, stats.StorageStats)
	return domain.ContainerStats{
		ID:          domain.ResourceID{Host: host, ID: containerID},
		Read:        stats.Read,
		CPUPercent:  cpuPercent(stats),
		CPUCores:    onlineCPUs(stats),
		MemoryUsage: memoryUsage(stats.MemoryStats),
		MemoryLimit: stats.MemoryStats.Limit,
		NetworkRx:   networkRx,
		NetworkTx:   networkTx,
		BlockRead:   blockRead,
		BlockWrite:  blockWrite,
		PIDs:        stats.PidsStats.Current,
	}
}

func cpuPercent(stats container.StatsResponse) float64 {
	if stats.CPUStats.CPUUsage.TotalUsage <= stats.PreCPUStats.CPUUsage.TotalUsage ||
		stats.CPUStats.SystemUsage <= stats.PreCPUStats.SystemUsage {
		return 0
	}
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage - stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemUsage - stats.PreCPUStats.SystemUsage)
	cores := onlineCPUs(stats)
	if cpuDelta <= 0 || systemDelta <= 0 || cores <= 0 {
		return 0
	}
	return cpuDelta / systemDelta * cores * 100
}

// onlineCPUs is how many CPUs the daemon reports online for this
// container. Older daemons leave OnlineCPUs unset and only fill the
// per-CPU usage slice, so fall back to its length. Returns 0 when neither
// is available — "unknown", which cpuPercent treats as "can't compute".
func onlineCPUs(stats container.StatsResponse) float64 {
	if stats.CPUStats.OnlineCPUs > 0 {
		return float64(stats.CPUStats.OnlineCPUs)
	}
	return float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
}

// memoryUsage is the container's memory without page cache, the way
// `docker stats` computes it (calculateMemUsageUnixNoCache in docker/cli):
// cgroup v1 reports total_inactive_file, cgroup v2 only inactive_file. v1's
// memory.stat also has a per-cgroup inactive_file, so the order matters —
// total_inactive_file has to win. The pre-19.03 "cache" key is not used.
func memoryUsage(stats container.MemoryStats) uint64 {
	usage := stats.Usage
	if v, ok := stats.Stats["total_inactive_file"]; ok && v < usage {
		return usage - v
	}
	if v := stats.Stats["inactive_file"]; v < usage {
		return usage - v
	}
	return usage
}

func blockIO(linux container.BlkioStats, windows container.StorageStats) (uint64, uint64) {
	read, write := windows.ReadSizeBytes, windows.WriteSizeBytes
	for _, entry := range linux.IoServiceBytesRecursive {
		switch strings.ToLower(entry.Op) {
		case "read":
			read += entry.Value
		case "write":
			write += entry.Value
		}
	}
	return read, write
}

func FromEventMessage(host domain.HostID, msg events.Message) domain.ContainerEvent {
	eventTime := time.Unix(msg.Time, 0)
	if msg.TimeNano != 0 {
		eventTime = time.Unix(0, msg.TimeNano)
	}
	return domain.ContainerEvent{
		ID:     domain.ResourceID{Host: host, ID: msg.Actor.ID},
		Action: string(msg.Action),
		Name:   msg.Actor.Attributes["name"],
		Time:   eventTime,
	}
}

func (p *LocalProvider) StartContainer(ctx context.Context, id domain.ResourceID) error {
	return p.cli.ContainerStart(ctx, id.ID, container.StartOptions{})
}

func (p *LocalProvider) StopContainer(ctx context.Context, id domain.ResourceID) error {
	return p.cli.ContainerStop(ctx, id.ID, container.StopOptions{})
}

func (p *LocalProvider) RestartContainer(ctx context.Context, id domain.ResourceID) error {
	return p.cli.ContainerRestart(ctx, id.ID, container.StopOptions{})
}

func (p *LocalProvider) SetContainerPaused(ctx context.Context, id domain.ResourceID, paused bool) error {
	if paused {
		return p.cli.ContainerPause(ctx, id.ID)
	}
	return p.cli.ContainerUnpause(ctx, id.ID)
}

func (p *LocalProvider) KillContainer(ctx context.Context, id domain.ResourceID) error {
	return p.cli.ContainerKill(ctx, id.ID, "KILL")
}

func (p *LocalProvider) RemoveContainer(ctx context.Context, id domain.ResourceID, force bool) error {
	return p.cli.ContainerRemove(ctx, id.ID, container.RemoveOptions{Force: force})
}

// UpdateRestartPolicy applies a new restart policy in place via Docker's
// ContainerUpdate endpoint — no stop/recreate needed. MaximumRetryCount is
// only honored for "on-failure"; Docker ignores it for the other policies
// (and ContainerUpdate leaves the rest of the container config untouched).
func (p *LocalProvider) UpdateRestartPolicy(ctx context.Context, id domain.ResourceID, policy string, maxRetries int) error {
	_, err := p.cli.ContainerUpdate(ctx, id.ID, container.UpdateConfig{
		RestartPolicy: container.RestartPolicy{
			Name:              container.RestartPolicyMode(policy),
			MaximumRetryCount: maxRetries,
		},
	})
	return err
}

// UpdateContainerResources applies CPU/memory limits to a running container
// via ContainerUpdate — no recreate needed. A value of 0 is sent as 0, which
// Docker's update endpoint may treat as "unchanged" (the UI re-inspects to
// catch that).
//
// Docker refuses to raise the memory limit above an already-set swap limit
// unless swap is updated in the same call, so when that would happen the swap
// limit moves with it: it keeps swap disabled (swap == memory) if it was
// disabled, and otherwise keeps Docker's own default of twice the memory.
func (p *LocalProvider) UpdateContainerResources(ctx context.Context, id domain.ResourceID, memoryBytes, nanoCPUs int64) error {
	resources := container.Resources{Memory: memoryBytes, NanoCPUs: nanoCPUs}
	if memoryBytes > 0 {
		if info, err := p.cli.ContainerInspect(ctx, id.ID); err == nil && info.ContainerJSONBase != nil && info.HostConfig != nil {
			if swap := info.HostConfig.MemorySwap; swap > 0 && memoryBytes > swap {
				if swap == info.HostConfig.Memory {
					resources.MemorySwap = memoryBytes
				} else {
					resources.MemorySwap = memoryBytes * 2
				}
			}
		}
	}
	_, err := p.cli.ContainerUpdate(ctx, id.ID, container.UpdateConfig{Resources: resources})
	return err
}

// PullImage decodes the pull's streamed JSON messages itself (rather than
// delegating to jsonmessage.DisplayJSONMessagesStream, which formats them
// for a human-readable io.Writer) so onProgress can drive a real status-bar
// indicator instead of the messages being discarded. Error detection
// mirrors DisplayJSONMessagesStream exactly (see JSONMessage.Display in the
// vendored source): a message's Error field fails the pull; nothing else
// does — in particular the deprecated ErrorMessage string field is never
// checked, matching today's behavior.
// pullOptions attaches the saved login for the image's registry, if any, as
// the daemon's X-Registry-Auth value (base64url JSON of an AuthConfig).
func (p *LocalProvider) pullOptions(image string) imagetypes.PullOptions {
	if p.RegistryLogin == nil {
		return imagetypes.PullOptions{}
	}
	host, _ := registry.SplitRef(image)
	key := registry.LoginHost(host)
	user, password, ok := p.RegistryLogin(key)
	if !ok {
		return imagetypes.PullOptions{}
	}
	server := key
	if key == "docker.io" {
		server = "https://index.docker.io/v1/"
	}
	data, err := json.Marshal(registrytypes.AuthConfig{Username: user, Password: password, ServerAddress: server})
	if err != nil {
		return imagetypes.PullOptions{}
	}
	return imagetypes.PullOptions{RegistryAuth: base64.URLEncoding.EncodeToString(data)}
}

func (p *LocalProvider) PullImage(ctx context.Context, image string, onProgress func(app.PullProgress)) error {
	rc, err := p.cli.ImagePull(ctx, image, p.pullOptions(image))
	if err != nil {
		return err
	}
	defer rc.Close()
	dec := json.NewDecoder(rc)
	for {
		var msg jsonmessage.JSONMessage
		if err := dec.Decode(&msg); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if msg.Error != nil {
			return msg.Error
		}
		if onProgress != nil {
			progress := app.PullProgress{Status: msg.Status, ID: msg.ID}
			if msg.Progress != nil {
				progress.Current = msg.Progress.Current
				progress.Total = msg.Progress.Total
			}
			onProgress(progress)
		}
	}
}

func (p *LocalProvider) Images(ctx context.Context) ([]domain.Image, error) {
	items, err := p.cli.ImageList(ctx, imagetypes.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	images := make([]domain.Image, 0, len(items))
	for _, item := range items {
		images = append(images, domain.Image{
			ID:          domain.ResourceID{Host: p.host.ID, ID: item.ID},
			RepoTags:    append([]string(nil), item.RepoTags...),
			RepoDigests: append([]string(nil), item.RepoDigests...),
			Size:        item.Size,
			Created:     time.Unix(item.Created, 0),
			Containers:  item.Containers,
			Dangling:    len(item.RepoTags) == 0,
		})
	}
	sort.Slice(images, func(i, j int) bool { return images[i].DisplayName() < images[j].DisplayName() })
	return images, nil
}

// RemoveImage deliberately leaves Force false so Docker protects images that
// are still referenced by a container or another image tag.
func (p *LocalProvider) RemoveImage(ctx context.Context, ref string) error {
	_, err := p.cli.ImageRemove(ctx, ref, imagetypes.RemoveOptions{})
	return err
}

// ImageHistory lists an image's layers (docker history), newest first.
func (p *LocalProvider) ImageHistory(ctx context.Context, ref string) ([]domain.ImageLayer, error) {
	items, err := p.cli.ImageHistory(ctx, ref)
	if err != nil {
		return nil, err
	}
	layers := make([]domain.ImageLayer, 0, len(items))
	for _, item := range items {
		layers = append(layers, domain.ImageLayer{
			ID:        item.ID,
			CreatedBy: item.CreatedBy,
			Created:   time.Unix(item.Created, 0),
			Size:      item.Size,
		})
	}
	return layers, nil
}

// Networks inspects each listed network before deriving attachment counts.
// The Docker client currently aliases network.Summary to network.Inspect,
// but its own docs allow list responses to diverge from full inspect data;
// removable/delete UI should not trust a possibly-sparse list response.
func (p *LocalProvider) Networks(ctx context.Context) ([]domain.Network, error) {
	items, err := p.cli.NetworkList(ctx, networktypes.ListOptions{})
	if err != nil {
		return nil, err
	}
	networks := make([]domain.Network, 0, len(items))
	for _, item := range items {
		inspect, err := p.cli.NetworkInspect(ctx, item.ID, networktypes.InspectOptions{Verbose: true})
		if err != nil {
			return nil, err
		}
		subnet := ""
		if len(inspect.IPAM.Config) > 0 {
			subnet = inspect.IPAM.Config[0].Subnet
		}
		networks = append(networks, domain.Network{
			ID:         inspect.ID,
			Name:       inspect.Name,
			Driver:     inspect.Driver,
			Scope:      inspect.Scope,
			Containers: len(inspect.Containers),
			Subnet:     subnet,
		})
	}
	sort.Slice(networks, func(i, j int) bool { return networks[i].Name < networks[j].Name })
	return networks, nil
}

func (p *LocalProvider) RemoveNetwork(ctx context.Context, id string) error {
	return p.cli.NetworkRemove(ctx, id)
}

// CreateNetwork creates a user-defined bridge network — the same shape
// `docker network create <name> [--subnet S --gateway G]` produces. Paste uses
// it name-only when a yanked container's network doesn't exist on the
// destination host.
func (p *LocalProvider) CreateNetwork(ctx context.Context, spec app.NetworkSpec) error {
	options := networktypes.CreateOptions{}
	if spec.Subnet != "" {
		options.IPAM = &networktypes.IPAM{
			Driver: "default",
			Config: []networktypes.IPAMConfig{{Subnet: spec.Subnet, Gateway: spec.Gateway}},
		}
	}
	_, err := p.cli.NetworkCreate(ctx, spec.Name, options)
	return err
}

// Volumes cross-references VolumeList against a fresh ContainerList (whose
// summary Mounts already carry each mount's Type and volume Name) to derive
// InUse, rather than trusting VolumeList's own usage data, which Docker only
// populates when explicitly requested and can be slow to compute.
func (p *LocalProvider) Volumes(ctx context.Context) ([]domain.Volume, error) {
	resp, err := p.cli.VolumeList(ctx, volumetypes.ListOptions{})
	if err != nil {
		return nil, err
	}
	containers, err := p.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	inUse := map[string]bool{}
	for _, ctr := range containers {
		for _, m := range ctr.Mounts {
			if m.Type == mount.TypeVolume && m.Name != "" {
				inUse[m.Name] = true
			}
		}
	}
	volumes := make([]domain.Volume, 0, len(resp.Volumes))
	for _, item := range resp.Volumes {
		if item == nil {
			continue
		}
		volumes = append(volumes, domain.Volume{
			Name:       item.Name,
			Driver:     item.Driver,
			Mountpoint: item.Mountpoint,
			InUse:      inUse[item.Name],
		})
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].Name < volumes[j].Name })
	return volumes, nil
}

// CreateVolume creates a named volume with the default local driver.
func (p *LocalProvider) CreateVolume(ctx context.Context, name string) error {
	_, err := p.cli.VolumeCreate(ctx, volumetypes.CreateOptions{Name: name})
	return err
}

// RemoveVolume deliberately leaves force false, matching RemoveImage's
// default, so Docker protects volumes still referenced by a container.
func (p *LocalProvider) RemoveVolume(ctx context.Context, name string) error {
	return p.cli.VolumeRemove(ctx, name, false)
}

func (p *LocalProvider) Close() error {
	if p.cli == nil {
		return nil
	}
	return p.cli.Close()
}

func FromSummary(host domain.HostID, item container.Summary) domain.Container {
	name := ""
	if len(item.Names) > 0 {
		name = strings.TrimPrefix(item.Names[0], "/")
	}
	created := time.Unix(item.Created, 0)
	labels := copyLabels(item.Labels)
	return domain.Container{
		ID:         domain.ResourceID{Host: host, ID: item.ID},
		Name:       name,
		Image:      item.Image,
		ImageID:    item.ImageID,
		Command:    item.Command,
		Created:    created,
		State:      normalizeState(item.State),
		Status:     item.Status,
		Health:     healthFromStatus(item.Status),
		Restarting: item.State == "restarting",
		Ports:      fromPorts(item.Ports),
		Labels:     labels,
		Compose:    composeFromLabels(labels),
	}
}

func FromInspect(host domain.HostID, inspect container.InspectResponse) domain.Container {
	labels := map[string]string{}
	if inspect.Config != nil {
		labels = copyLabels(inspect.Config.Labels)
	}
	ctr := domain.Container{
		ID:      domain.ResourceID{Host: host, ID: inspect.ID},
		Name:    strings.TrimPrefix(inspect.Name, "/"),
		Labels:  labels,
		Compose: composeFromLabels(labels),
	}
	if inspect.Config != nil {
		ctr.Image = inspect.Config.Image
		ctr.Env = append([]string(nil), inspect.Config.Env...)
		ctr.Command = domain.JoinShellWords([]string(inspect.Config.Cmd))
		ctr.Entrypoint = domain.JoinShellWords([]string(inspect.Config.Entrypoint))
		ctr.Hostname = inspect.Config.Hostname
		ctr.WorkingDir = inspect.Config.WorkingDir
		ctr.User = inspect.Config.User
		ctr.StopSignal = inspect.Config.StopSignal
		ctr.StopTimeout = inspect.Config.StopTimeout
		for port := range inspect.Config.ExposedPorts {
			ctr.ExposedPorts = append(ctr.ExposedPorts, domain.Port{Private: uint16(port.Int()), Type: port.Proto()})
		}
		sort.Slice(ctr.ExposedPorts, func(i, j int) bool { return ctr.ExposedPorts[i].Private < ctr.ExposedPorts[j].Private })
		if inspect.Config.Healthcheck != nil {
			ctr.HealthCheck = &domain.HealthCheck{
				Test:        append([]string(nil), inspect.Config.Healthcheck.Test...),
				Interval:    inspect.Config.Healthcheck.Interval,
				Timeout:     inspect.Config.Healthcheck.Timeout,
				Retries:     inspect.Config.Healthcheck.Retries,
				StartPeriod: inspect.Config.Healthcheck.StartPeriod,
			}
		}
	}
	if inspect.Image != "" {
		ctr.ImageID = inspect.Image
	}
	if inspect.ContainerJSONBase != nil {
		ctr.Created = parseDockerTime(inspect.Created)
	}
	if inspect.State != nil {
		ctr.State = normalizeState(inspect.State.Status)
		ctr.Status = inspect.State.Status
		ctr.Restarting = inspect.State.Restarting
		ctr.RestartCount = inspect.RestartCount
		if inspect.State.Health != nil {
			ctr.Health = domain.HealthState(inspect.State.Health.Status)
		}
	}
	if inspect.HostConfig != nil {
		hc := inspect.HostConfig
		ctr.NetworkMode = string(hc.NetworkMode)
		ctr.RestartPolicy = string(hc.RestartPolicy.Name)
		ctr.RestartMaxRetries = hc.RestartPolicy.MaximumRetryCount
		ctr.AutoRemove = hc.AutoRemove
		if hc.PortBindings != nil {
			ctr.ConfiguredPorts = []domain.Port{}
			for port, bindings := range hc.PortBindings {
				for _, binding := range bindings {
					ctr.ConfiguredPorts = append(ctr.ConfiguredPorts, expandPortBinding(port, binding)...)
				}
			}
			sort.Slice(ctr.ConfiguredPorts, func(i, j int) bool {
				a, b := ctr.ConfiguredPorts[i], ctr.ConfiguredPorts[j]
				if a.Private != b.Private {
					return a.Private < b.Private
				}
				if a.Type != b.Type {
					return a.Type < b.Type
				}
				if a.Public != b.Public {
					return a.Public < b.Public
				}
				return a.IP < b.IP
			})
		}
		ctr.Privileged = hc.Privileged
		ctr.CapAdd = append([]string(nil), []string(hc.CapAdd)...)
		ctr.CapDrop = append([]string(nil), []string(hc.CapDrop)...)
		ctr.MemoryBytes = hc.Memory
		ctr.NanoCPUs = hc.NanoCPUs
		ctr.DNS = append([]string(nil), hc.DNS...)
		ctr.DNSSearch = append([]string(nil), hc.DNSSearch...)
		ctr.ReadonlyRootfs = hc.ReadonlyRootfs
		ctr.SecurityOpt = append([]string(nil), hc.SecurityOpt...)
		ctr.LogDriver = hc.LogConfig.Type
		if len(hc.LogConfig.Config) > 0 {
			ctr.LogOptions = copyLabels(hc.LogConfig.Config)
		}
		if len(hc.Tmpfs) > 0 {
			ctr.Tmpfs = copyLabels(hc.Tmpfs)
		}
		for _, d := range hc.Devices {
			ctr.Devices = append(ctr.Devices, domain.Device{
				PathOnHost:        d.PathOnHost,
				PathInContainer:   d.PathInContainer,
				CgroupPermissions: d.CgroupPermissions,
			})
		}
	}
	ctr.Mounts = fromMounts(inspect.Mounts)
	if inspect.NetworkSettings != nil && inspect.NetworkSettings.Networks != nil {
		ctr.NetworkAliases = map[string][]string{}
		for name, ep := range inspect.NetworkSettings.Networks {
			ctr.Networks = append(ctr.Networks, name)
			if ep != nil && len(ep.Aliases) > 0 {
				ctr.NetworkAliases[name] = append([]string(nil), ep.Aliases...)
			}
		}
		sort.Strings(ctr.Networks)
	}
	if inspect.NetworkSettings != nil {
		for port, bindings := range inspect.NetworkSettings.Ports {
			private := uint16(port.Int())
			proto := port.Proto()
			if len(bindings) == 0 {
				ctr.Ports = append(ctr.Ports, domain.Port{Private: private, Type: proto})
				continue
			}
			for _, binding := range bindings {
				ctr.Ports = append(ctr.Ports, domain.Port{IP: binding.HostIP, Private: private, Public: parsePort(binding.HostPort), Type: proto})
			}
		}
	}
	sort.Slice(ctr.Ports, func(i, j int) bool {
		if ctr.Ports[i].Private == ctr.Ports[j].Private {
			return ctr.Ports[i].Public < ctr.Ports[j].Public
		}
		return ctr.Ports[i].Private < ctr.Ports[j].Private
	})
	return ctr
}

func composeFromLabels(labels map[string]string) domain.ComposeRef {
	return domain.ComposeRef{
		Project:         labels[domain.LabelComposeProject],
		Service:         labels[domain.LabelComposeService],
		ContainerNumber: labels[domain.LabelComposeContainerNo],
		ConfigFiles:     labels[domain.LabelComposeConfigFiles],
	}
}

func normalizeState(state string) domain.ContainerState {
	switch strings.ToLower(state) {
	case "running":
		return domain.StateRunning
	case "paused":
		return domain.StatePaused
	case "restarting":
		return domain.StateRestarting
	case "exited", "created", "removing":
		return domain.StateStopped
	case "dead":
		return domain.StateDead
	default:
		return domain.StateUnknown
	}
}

func healthFromStatus(status string) domain.HealthState {
	lower := strings.ToLower(status)
	switch {
	case strings.Contains(lower, "unhealthy"):
		return domain.HealthUnhealthy
	case strings.Contains(lower, "healthy"):
		return domain.HealthHealthy
	case strings.Contains(lower, "health: starting"):
		return domain.HealthStarting
	default:
		return domain.HealthNone
	}
}

func fromPorts(ports []container.Port) []domain.Port {
	out := make([]domain.Port, 0, len(ports))
	for _, port := range ports {
		out = append(out, domain.Port{
			IP:      port.IP,
			Private: uint16(port.PrivatePort),
			Public:  uint16(port.PublicPort),
			Type:    port.Type,
		})
	}
	return out
}

func fromMounts(mounts []container.MountPoint) []domain.Mount {
	out := make([]domain.Mount, 0, len(mounts))
	for _, mount := range mounts {
		out = append(out, domain.Mount{
			Type:        string(mount.Type),
			Name:        mount.Name,
			Source:      mount.Source,
			Destination: mount.Destination,
			Mode:        mount.Mode,
			ReadWrite:   mount.RW,
		})
	}
	return out
}

// expandPortBinding is one binding of a PortMap key as domain.Ports. A key
// can name a range ("8000-8010/tcp") when a client other than the docker CLI
// published one; port.Int() is 0 for those, which showed up as a bogus
// container port 0. Container port start+i pairs with host port start+i when
// the host side is a range of the same length; otherwise every port gets the
// host side's first port.
func expandPortBinding(port nat.Port, binding nat.PortBinding) []domain.Port {
	single := domain.Port{IP: binding.HostIP, Private: uint16(port.Int()), Public: parsePort(binding.HostPort), Type: port.Proto()}
	start, end, err := port.Range()
	if err != nil || start == end {
		return []domain.Port{single}
	}
	hostStart, hostEnd, err := nat.ParsePortRangeToInt(binding.HostPort)
	if err != nil {
		return []domain.Port{single}
	}
	out := make([]domain.Port, 0, end-start+1)
	for i := 0; i <= end-start; i++ {
		public := hostStart
		if hostEnd-hostStart == end-start {
			public = hostStart + i
		}
		out = append(out, domain.Port{IP: binding.HostIP, Private: uint16(start + i), Public: uint16(public), Type: port.Proto()})
	}
	return out
}

func copyLabels(labels map[string]string) map[string]string {
	out := make(map[string]string, len(labels))
	for key, value := range labels {
		out[key] = value
	}
	return out
}

func parseDockerTime(value string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parsePort(value string) uint16 {
	var port uint16
	_, _ = fmt.Sscanf(value, "%d", &port)
	return port
}
