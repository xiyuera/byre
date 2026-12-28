package lease

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

// LeaseStatus is one row of the read-only status view. Identity never carries the full key:
// Identity combines the stable name (when configured) with a 12-character fingerprint prefix.
type LeaseStatus struct {
	Identity          string  `json:"identity"`
	Name              string  `json:"name,omitempty"`
	FingerprintPrefix string  `json:"fingerprint_prefix"`
	Backend           string  `json:"backend"`
	Instance          string  `json:"instance"`
	InstanceUID       string  `json:"instance_uid,omitempty"`
	Address           string  `json:"address,omitempty"`
	State             string  `json:"state"`
	Phase             string  `json:"phase"`
	LastSeen          string  `json:"last_seen,omitempty"`
	IdleSeconds       float64 `json:"idle_seconds"`
	Expired           bool    `json:"expired"`
	Refs              int     `json:"refs"`
	Revision          string  `json:"revision"`
}

// BackendStatus summarises one driver's instance inventory and warm pool. Instances is nil only
// when the driver's List call failed (Error then explains why). A driver that returns an empty
// list instead of an error — a `command` backend with no `command.list` — reports 0 instances
// and no Error.
type BackendStatus struct {
	Name         string `json:"name"`
	Instances    *int   `json:"instances,omitempty"`
	WarmPool     int    `json:"warm_pool"`
	PoolTarget   int    `json:"pool_target"`
	PoolInflight int    `json:"pool_inflight"`
	Error        string `json:"error,omitempty"`
}

// StatusReport is the payload served by GET /status.
type StatusReport struct {
	CollectedAt  time.Time       `json:"collected_at"`
	LeaseCount   int             `json:"lease_count"`
	Leases       []LeaseStatus   `json:"leases"`
	Backends     []BackendStatus `json:"backends"`
	TTLSeconds   float64         `json:"ttl_seconds"`
	GraceSeconds float64         `json:"grace_seconds"`
	Draining     bool            `json:"draining"`
	Role         string          `json:"role"`
	StoreError   string          `json:"store_error,omitempty"`
}

type statusAccumulator struct {
	row      LeaseStatus
	lastSeen time.Time
	revision string
}

// Status builds a read-only snapshot of the lease table without changing TTLs, connection counts,
// reaper state or the store. With a store configured (lease.store: crd) it merges the durable rows
// with the in-memory table, so a follower replica — whose in-memory table is empty — still reports
// every lease. With no store it reads the in-memory lease table directly.
func (m *Manager) Status(ctx context.Context) StatusReport {
	m.mu.Lock()
	store := m.store
	ttl := m.ttl
	grace := m.grace
	horizon := m.ttl + m.grace
	now := m.now()
	names := make(map[string]string, len(m.names))
	for fp, name := range m.names {
		names[fp] = name
	}
	type memLease struct {
		identity string
		inst     backend.Instance
		backend  string
		lastSeen time.Time
		refs     int
		state    string
		revision string
	}
	mem := make([]memLease, 0, len(m.byIdentity))
	for id, e := range m.byIdentity {
		mem = append(mem, memLease{
			identity: id, inst: e.Instance, backend: e.Backend,
			lastSeen: e.LastSeen, refs: e.refs, state: e.state.String(),
			revision: leaseRevision(id, e.Instance, e.LastSeen, e.refs, e.state.String()),
		})
	}
	m.mu.Unlock()

	fs := m.FillState()
	merged := make(map[string]statusAccumulator)
	storeErr := ""

	if store != nil {
		bindings, err := store.List(ctx)
		if err != nil {
			storeErr = err.Error()
		} else {
			for _, b := range bindings {
				name := b.Name
				if name == "" {
					name = names[b.Identity]
				}
				phase := b.Phase
				if phase == "" {
					phase = "Leased"
				}
				merged[b.Identity] = statusAccumulator{
					row: LeaseStatus{
						Name: name, Backend: b.Backend, Instance: b.Instance,
						InstanceUID: b.InstanceUID, State: strings.ToLower(phase), Phase: phase,
					},
					lastSeen: b.LastSeen,
					revision: leaseRevision(b.Identity, backend.Instance{ID: b.Instance, UID: b.InstanceUID}, b.LastSeen, 0, strings.ToLower(phase)),
				}
			}
		}
	}

	// Overlay in-process rows: they hold the live connection count, lifecycle state and the freshest
	// idle clock. An unpersisted lease (store write failed) still appears here.
	for _, ml := range mem {
		acc, ok := merged[ml.identity]
		if !ok {
			acc = statusAccumulator{row: LeaseStatus{Backend: ml.backend}}
		}
		if n := names[ml.identity]; n != "" {
			acc.row.Name = n
		}
		acc.row.Backend = ml.backend
		acc.row.Instance = ml.inst.ID
		if ml.inst.UID != "" {
			acc.row.InstanceUID = ml.inst.UID
		}
		if ml.inst.Addr != "" {
			acc.row.Address = ml.inst.Addr
		}
		acc.row.State = ml.state
		switch ml.state {
		case "pending":
			acc.row.Phase = "Pending"
		case "draining":
			acc.row.Phase = "Draining"
		default:
			acc.row.Phase = "Leased"
		}
		// Keep whichever observation of the idle clock is newer (store Touch may have run recently).
		if ml.lastSeen.After(acc.lastSeen) {
			acc.lastSeen = ml.lastSeen
		}
		acc.row.Refs = ml.refs
		acc.revision = ml.revision
		merged[ml.identity] = acc
	}

	rep := m.finishStatus(ctx, now, horizon, merged, storeErr, fs)
	rep.TTLSeconds = ttl.Seconds()
	rep.GraceSeconds = grace.Seconds()
	rep.Role = "standalone"
	return rep
}

func (m *Manager) finishStatus(ctx context.Context, now time.Time, horizon time.Duration, merged map[string]statusAccumulator, storeErr string, fs FillState) StatusReport {
	backends := make([]BackendStatus, 0, len(m.backends))
	namesByBackend := make([]string, 0, len(m.backends))
	for name := range m.backends {
		namesByBackend = append(namesByBackend, name)
	}
	sort.Strings(namesByBackend)

	for _, name := range namesByBackend {
		drv := m.backends[name]
		bs := BackendStatus{
			Name:         name,
			WarmPool:     fs.Warm[name],
			PoolTarget:   fs.Targets[name],
			PoolInflight: fs.Inflight[name],
		}
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		listed, err := drv.List(lctx)
		cancel()
		if err != nil {
			bs.Error = err.Error()
		} else {
			n := len(listed)
			bs.Instances = &n
			byInstID := make(map[string]backend.Instance, len(listed))
			for _, in := range listed {
				byInstID[in.ID] = in
			}
			for key, acc := range merged {
				if acc.row.Backend != name {
					continue
				}
				in, found := byInstID[acc.row.Instance]
				if !found {
					continue
				}
				if in.Addr != "" {
					acc.row.Address = in.Addr
				}
				if acc.row.InstanceUID == "" {
					acc.row.InstanceUID = in.UID
				}
				merged[key] = acc
			}
		}
		backends = append(backends, bs)
	}

	out := make([]LeaseStatus, 0, len(merged))
	for id, acc := range merged {
		row := acc.row
		row.FingerprintPrefix = fingerprintPrefix(id)
		row.Identity = displayIdentity(row.Name, id)
		if acc.revision != "" {
			row.Revision = acc.revision
		}
		if !acc.lastSeen.IsZero() {
			row.LastSeen = acc.lastSeen.UTC().Format(time.RFC3339)
			idle := now.Sub(acc.lastSeen).Seconds()
			if idle < 0 {
				idle = 0
			}
			row.IdleSeconds = math.Round(idle*10) / 10
			row.Expired = row.Refs == 0 && now.Sub(acc.lastSeen) >= horizon
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Backend != out[j].Backend {
			return out[i].Backend < out[j].Backend
		}
		return out[i].Identity < out[j].Identity
	})

	rep := StatusReport{
		CollectedAt: now.UTC(),
		LeaseCount:  len(out),
		Leases:      out,
		Backends:    backends,
	}
	if storeErr != "" {
		rep.StoreError = storeErr
	}
	return rep
}

func fingerprintPrefix(identity string) string {
	s := strings.TrimPrefix(identity, "SHA256:")
	s = strings.TrimRight(s, "=")
	const n = 12
	if len(s) > n {
		return s[:n]
	}
	return s
}
