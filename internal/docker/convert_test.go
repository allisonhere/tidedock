package docker

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"

	"github.com/allisonhere/whatthedock/internal/domain"
)

func TestFromSummaryMapsComposeLabelsAndHealth(t *testing.T) {
	ctr := FromSummary("local", container.Summary{
		ID:      "abcdef",
		Names:   []string{"/media-radarr-1"},
		Image:   "lscr.io/linuxserver/radarr:latest",
		ImageID: "sha256:123",
		State:   "running",
		Status:  "Up 2 minutes (healthy)",
		Labels: map[string]string{
			domain.LabelComposeProject:     "media",
			domain.LabelComposeService:     "radarr",
			domain.LabelComposeContainerNo: "1",
		},
	})

	if ctr.ID.Host != "local" || ctr.ID.ID != "abcdef" {
		t.Fatalf("id = %#v", ctr.ID)
	}
	if ctr.Name != "media-radarr-1" {
		t.Fatalf("name = %q", ctr.Name)
	}
	if ctr.Compose.Project != "media" || ctr.Compose.Service != "radarr" {
		t.Fatalf("compose = %#v", ctr.Compose)
	}
	if ctr.State != domain.StateRunning || ctr.Health != domain.HealthHealthy {
		t.Fatalf("state/health = %q/%q", ctr.State, ctr.Health)
	}
}

func TestFromStatsAggregatesDockerStats(t *testing.T) {
	read := time.Unix(100, 0)
	stats := FromStats("local", "abcdef", container.StatsResponse{
		Read: read,
		CPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 300, PercpuUsage: []uint64{1, 2}},
			SystemUsage: 1100,
			OnlineCPUs:  2,
		},
		PreCPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 100},
			SystemUsage: 100,
		},
		MemoryStats: container.MemoryStats{
			Usage: 512,
			Limit: 1024,
			Stats: map[string]uint64{"inactive_file": 128},
		},
		Networks: map[string]container.NetworkStats{
			"bridge": {RxBytes: 10, TxBytes: 20},
			"app":    {RxBytes: 30, TxBytes: 40},
		},
		BlkioStats: container.BlkioStats{IoServiceBytesRecursive: []container.BlkioStatEntry{
			{Op: "Read", Value: 50},
			{Op: "Write", Value: 70},
		}},
		PidsStats: container.PidsStats{Current: 9},
	})

	if stats.ID.Host != "local" || stats.ID.ID != "abcdef" {
		t.Fatalf("id = %#v", stats.ID)
	}
	if stats.Read != read {
		t.Fatalf("read = %v, want %v", stats.Read, read)
	}
	if stats.CPUPercent != 40 {
		t.Fatalf("CPUPercent = %v, want 40", stats.CPUPercent)
	}
	// CPUPercent is per-core-normalized (0..CPUCores*100), so the core
	// count has to survive the conversion — it's the only thing that lets
	// the UI turn a sum of container percentages back into a fraction of
	// real host capacity.
	if stats.CPUCores != 2 {
		t.Fatalf("CPUCores = %v, want 2", stats.CPUCores)
	}
	if stats.MemoryUsage != 384 || stats.MemoryLimit != 1024 {
		t.Fatalf("memory = %d/%d, want 384/1024", stats.MemoryUsage, stats.MemoryLimit)
	}
	if stats.NetworkRx != 40 || stats.NetworkTx != 60 {
		t.Fatalf("network = %d/%d, want 40/60", stats.NetworkRx, stats.NetworkTx)
	}
	if stats.BlockRead != 50 || stats.BlockWrite != 70 {
		t.Fatalf("block = %d/%d, want 50/70", stats.BlockRead, stats.BlockWrite)
	}
	if stats.PIDs != 9 {
		t.Fatalf("PIDs = %d, want 9", stats.PIDs)
	}
}

func TestFromEventMessageMapsContainerEvent(t *testing.T) {
	got := FromEventMessage("local", events.Message{
		Action:   events.ActionDie,
		Actor:    events.Actor{ID: "abcdef"},
		TimeNano: time.Unix(100, 200).UnixNano(),
	})

	if got.ID != (domain.ResourceID{Host: "local", ID: "abcdef"}) {
		t.Fatalf("ID = %#v, want local/abcdef", got.ID)
	}
	if got.Action != string(events.ActionDie) {
		t.Fatalf("Action = %q, want %q", got.Action, events.ActionDie)
	}
	if want := time.Unix(100, 200); !got.Time.Equal(want) {
		t.Fatalf("Time = %v, want %v", got.Time, want)
	}
}

func TestFromEventMessageCarriesTheContainerName(t *testing.T) {
	got := FromEventMessage("local", events.Message{
		Action: events.ActionStart,
		Actor:  events.Actor{ID: "abcdef", Attributes: map[string]string{"name": "radarr-1", "image": "radarr"}},
	})
	if got.Name != "radarr-1" {
		t.Fatalf("Name = %q, want radarr-1 from the actor attributes", got.Name)
	}
	if bare := FromEventMessage("local", events.Message{Actor: events.Actor{ID: "x"}}); bare.Name != "" {
		t.Fatalf("Name = %q for an event with no attributes, want empty", bare.Name)
	}
}

// TestFromInspectCapturesNetworkMode guards the paste bug where a
// host-networked container's "host" network was treated as a normal
// attachment — Docker rejects that with "container must be created in host
// network mode". The mode has to be carried through from inspect.
func TestFromInspectCapturesNetworkMode(t *testing.T) {
	ctr := FromInspect("local", container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:         "abc",
			Name:       "/dash",
			HostConfig: &container.HostConfig{NetworkMode: "host"},
		},
		Config: &container.Config{Image: "dash:latest"},
	})
	if ctr.NetworkMode != "host" {
		t.Fatalf("NetworkMode = %q, want host", ctr.NetworkMode)
	}
}
