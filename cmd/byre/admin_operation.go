package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	adminCacheLimit = 256
	adminCacheTTL   = time.Hour
)

// errAdminCapacity is returned by operationRegistry.create when all 256 slots hold
// active (queued/running) operations. The admin layer maps it to HTTP 503 with the
// stable application code "capacity_exhausted" and retryable:true (the request was
// not executed and is safe to retry with the same Idempotency-Key).
var errAdminCapacity = errors.New("admin operation capacity exhausted: all slots are in use by active operations")

// capacityBusySpec is the retryable 503 returned when either the idempotency cache
// or the operation registry is full of in-flight entries. Code "capacity_exhausted"
// is deliberately specific: the caller knows nothing ran on its behalf.
func capacityBusySpec(what string) apiErrorSpec {
	return apiErrorSpec{
		status:    http.StatusServiceUnavailable,
		code:      "capacity_exhausted",
		message:   what + " capacity is full of in-flight work; nothing was started and the request can be retried",
		retryable: true,
	}
}

type idemResult struct {
	status int
	body   any
}

type idemState int

const (
	idemNew idemState = iota
	idemReplay
	idemConflict
	idemInFlight
	idemBusy
)

type idemEntry struct {
	fingerprint string
	done        chan struct{}
	ready       bool
	result      idemResult
	touched     time.Time
}

// idempotencyCache is a bounded (256-entry, 1-hour LRU) in-memory cache. Process
// restart intentionally clears it; callers must not blindly replay dangerous writes.
type idempotencyCache struct {
	mu      sync.Mutex
	entries map[string]*idemEntry
	order   []string // oldest to newest
	now     func() time.Time
}

func newIdempotencyCache() *idempotencyCache {
	return &idempotencyCache{entries: make(map[string]*idemEntry), now: time.Now}
}

// pruneLocked removes only expired *ready* entries. In-flight entries are never
// expired or evicted here: losing one would let a same-key retry execute twice.
func (c *idempotencyCache) pruneLocked(now time.Time) {
	kept := c.order[:0]
	for _, k := range c.order {
		e, ok := c.entries[k]
		if !ok {
			continue
		}
		if e.ready && now.Sub(e.touched) > adminCacheTTL {
			delete(c.entries, k)
			continue
		}
		kept = append(kept, k)
	}
	c.order = kept
}

func (c *idempotencyCache) touchOrderLocked(key string) {
	for i, k := range c.order {
		if k == key {
			copy(c.order[i:], c.order[i+1:])
			c.order[len(c.order)-1] = key
			return
		}
	}
	c.order = append(c.order, key)
}

func (c *idempotencyCache) begin(key, fingerprint string) (idemResult, idemState, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.pruneLocked(now)
	if e, ok := c.entries[key]; ok {
		if e.fingerprint != fingerprint {
			return idemResult{}, idemConflict, nil
		}
		if e.ready {
			c.touchOrderLocked(key)
			return e.result, idemReplay, nil
		}
		return idemResult{}, idemInFlight, e.done
	}
	// Make room only by evicting completed LRU entries. In-flight (!ready) slots are
	// never evicted; if all 256 are executing, report idemBusy before creating work.
	for len(c.entries) >= adminCacheLimit {
		evicted := false
		for i, k := range c.order {
			if cand, ok := c.entries[k]; ok && cand.ready {
				delete(c.entries, k)
				c.order = append(c.order[:i], c.order[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			return idemResult{}, idemBusy, nil
		}
	}
	e := &idemEntry{fingerprint: fingerprint, done: make(chan struct{}), touched: now}
	c.entries[key] = e
	c.touchOrderLocked(key)
	return idemResult{}, idemNew, e.done
}

func (c *idempotencyCache) abort(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && !e.ready {
		delete(c.entries, key)
		close(e.done)
	}
}

func (c *idempotencyCache) complete(key string, res idemResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && !e.ready {
		e.result = res
		e.ready = true
		e.touched = c.now()
		close(e.done)
		c.touchOrderLocked(key)
	}
}

type opError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

type adminOperation struct {
	OperationID string            `json:"operation_id"`
	Action      string            `json:"action"`
	Status      string            `json:"status"`
	Subject     map[string]string `json:"subject"`
	SubmittedAt time.Time         `json:"submitted_at"`
	FinishedAt  *time.Time        `json:"finished_at"`
	Result      any               `json:"result"`
	Error       *opError          `json:"error"`
}

type operationRegistry struct {
	mu    sync.Mutex
	ops   map[string]adminOperation
	order []string
	now   func() time.Time
}

func newOperationRegistry() *operationRegistry {
	return &operationRegistry{ops: make(map[string]adminOperation), now: time.Now}
}

func randomTokenID(prefix string, bytesN int) string {
	b := make([]byte, bytesN)
	if _, err := rand.Read(b); err != nil {
		return prefix + hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))[:16]
	}
	return prefix + hex.EncodeToString(b)
}

func (r *operationRegistry) pruneLocked(now time.Time, enforceCap bool) {
	kept := r.order[:0]
	for _, id := range r.order {
		op, ok := r.ops[id]
		if !ok {
			continue
		}
		// Only finished operations expire; queued/running operations remain queryable forever
		// while running so a client can never lose track of a write that is still executing.
		if op.FinishedAt != nil && now.Sub(*op.FinishedAt) > adminCacheTTL {
			delete(r.ops, id)
			continue
		}
		kept = append(kept, id)
	}
	r.order = kept
	if !enforceCap {
		return
	}
	// Evict oldest *finished* records only; never queued/running.
	for len(r.ops) >= adminCacheLimit {
		evicted := false
		for i, id := range r.order {
			if op, ok := r.ops[id]; ok && op.FinishedAt != nil {
				delete(r.ops, id)
				r.order = append(r.order[:i], r.order[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			return
		}
	}
}

func (r *operationRegistry) create(action string, subject map[string]string) (adminOperation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now(), true)
	if len(r.ops) >= adminCacheLimit {
		return adminOperation{}, errAdminCapacity
	}
	op := adminOperation{
		OperationID: randomTokenID("op_", 8),
		Action:      action,
		Status:      "queued",
		Subject:     subject,
		SubmittedAt: r.now().UTC(),
	}
	r.ops[op.OperationID] = op
	r.order = append(r.order, op.OperationID)
	return op, nil
}

func (r *operationRegistry) start(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if op, ok := r.ops[id]; ok {
		op.Status = "running"
		r.ops[id] = op
	}
}

func (r *operationRegistry) finish(id string, result any, err *opError) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if op, ok := r.ops[id]; ok {
		now := r.now().UTC()
		op.FinishedAt = &now
		op.Result = result
		op.Error = err
		if err != nil {
			op.Status = "failed"
		} else {
			op.Status = "succeeded"
		}
		r.ops[id] = op
		// Completion time orders the finished LRU segment.
		for i, k := range r.order {
			if k == id {
				copy(r.order[i:], r.order[i+1:])
				r.order[len(r.order)-1] = id
				break
			}
		}
	}
}

func (r *operationRegistry) get(id string) (adminOperation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now(), false)
	op, ok := r.ops[id]
	return op, ok
}
