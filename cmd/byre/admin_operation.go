package main

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

const (
	adminCacheLimit = 256
	adminCacheTTL   = time.Hour
)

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
	for len(c.entries) >= adminCacheLimit && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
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
	e := &idemEntry{fingerprint: fingerprint, done: make(chan struct{}), touched: now}
	c.entries[key] = e
	c.touchOrderLocked(key)
	// Evict LRU idle entries if the cap was reached (prune above skips in-flight).
	for len(c.entries) > adminCacheLimit {
		removed := false
		for i := 0; i < len(c.order); i++ {
			k := c.order[i]
			if cand := c.entries[k]; cand.ready {
				delete(c.entries, k)
				c.order = append(c.order[:i], c.order[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			break // never evict an in-flight operation's idempotency slot
		}
	}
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
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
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
		ref := op.SubmittedAt
		if op.FinishedAt != nil {
			ref = *op.FinishedAt
		}
		if now.Sub(ref) > adminCacheTTL {
			delete(r.ops, id)
			continue
		}
		kept = append(kept, id)
	}
	r.order = kept
	if !enforceCap {
		return
	}
	for len(r.ops) >= adminCacheLimit && len(r.order) > 0 {
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.ops, oldest)
	}
}

func (r *operationRegistry) create(action string, subject map[string]string) adminOperation {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now(), true)
	op := adminOperation{
		OperationID: randomTokenID("op_", 8),
		Action:      action,
		Status:      "queued",
		Subject:     subject,
		SubmittedAt: r.now().UTC(),
	}
	r.ops[op.OperationID] = op
	r.order = append(r.order, op.OperationID)
	return op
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
	}
}

func (r *operationRegistry) get(id string) (adminOperation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now(), false)
	op, ok := r.ops[id]
	return op, ok
}
