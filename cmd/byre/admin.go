package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/leader"
	"github.com/xiyuera/byre/internal/lease"
)

const (
	maxAdminBodyBytes = 16 << 10
	adminWriteTimeout = 30 * time.Second
	forwardedHeader   = "X-Byre-Admin-Forwarded"
)

func validateAdminToken(token string) error {
	if token == "" {
		return nil
	}
	if !utf8.ValidString(token) || len([]byte(token)) < 32 {
		return errors.New("BYRE_ADMIN_TOKEN must be valid UTF-8 and at least 32 bytes")
	}
	return nil
}

type adminConfig struct {
	Token         string
	Manager       *lease.Manager
	Backends      map[string]backend.Backend
	Drain         *drainController
	Elector       *leader.Elector
	CloseIdentity func(string)
	HealthPort    string
	Logger        *slog.Logger
	StatsFn       func() leader.Stats // test seam; nil uses Elector
}

type adminService struct {
	token         string
	mgr           *lease.Manager
	backends      map[string]backend.Backend
	drain         *drainController
	elector       *leader.Elector
	statsFn       func() leader.Stats
	closeIdentity func(string)
	healthPort    string
	logger        *slog.Logger
	idem          *idempotencyCache
	ops           *operationRegistry
	client        *http.Client
}

func newAdminService(cfg adminConfig) *adminService {
	if cfg.HealthPort == "" {
		cfg.HealthPort = "8099"
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Backends == nil {
		cfg.Backends = map[string]backend.Backend{}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ResponseHeaderTimeout: 5 * time.Second,
		DisableCompression:    true,
	}
	return &adminService{
		token:         cfg.Token,
		mgr:           cfg.Manager,
		backends:      cfg.Backends,
		drain:         cfg.Drain,
		elector:       cfg.Elector,
		statsFn:       cfg.StatsFn,
		closeIdentity: cfg.CloseIdentity,
		healthPort:    cfg.HealthPort,
		logger:        cfg.Logger,
		idem:          newIdempotencyCache(),
		ops:           newOperationRegistry(),
		client: &http.Client{
			Transport: transport,
			Timeout:   40 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (s *adminService) register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/capabilities", http.HandlerFunc(s.publicCapabilities))
	mux.Handle("GET /api/v1/admin/capabilities", s.protected("capabilities", false, s.adminCapabilities))
	mux.Handle("POST /api/v1/admin/leases/renew", s.protected("renew", true, s.renewLease))
	mux.Handle("POST /api/v1/admin/leases/release", s.protected("release", true, s.releaseOrRebuild(false)))
	mux.Handle("POST /api/v1/admin/leases/rebuild", s.protected("rebuild", true, s.releaseOrRebuild(true)))
	mux.Handle("POST /api/v1/admin/backends/pool-target", s.protected("pool_target", true, s.poolTarget))
	mux.Handle("POST /api/v1/admin/drain", s.protected("drain", true, s.adminDrain))
	mux.Handle("GET /api/v1/admin/operations/{operation_id}", s.protected("get_operation", false, s.getOperation))
}

func (s *adminService) legacyDrainHandler() http.Handler {
	return s.protected("drain", true, s.legacyDrain)
}

func (s *adminService) publicCapabilities(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]bool{"admin_enabled": s.token != ""})
}

type apiErrorSpec struct {
	status    int
	code      string
	message   string
	retryable bool
	details   map[string]any
}

type apiErrorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

type apiErrorEnvelope struct {
	RequestID string       `json:"request_id"`
	Error     apiErrorBody `json:"error"`
}

type auditMeta struct {
	action      string
	identity    string
	backend     string
	instance    string
	reason      string
	operationID string
	errorCode   string
	async       bool
}

type ctxKey int

const (
	ctxMeta ctxKey = iota
	ctxRequestID
)

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusRecorder) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (s *adminService) protected(action string, isWrite bool, next func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		start := time.Now()
		reqID := randomTokenID("req_", 6)
		meta := &auditMeta{action: action, reason: action}
		ctx := context.WithValue(r.Context(), ctxMeta, meta)
		ctx = context.WithValue(ctx, ctxRequestID, reqID)
		r = r.WithContext(ctx)
		sw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			if !isWrite || meta.async {
				return
			}
			outcome := "success"
			errCode := meta.errorCode
			if sw.status >= 400 || errCode != "" {
				outcome = "error"
				if errCode == "" {
					errCode = "internal_error"
				}
			}
			s.emitAudit(auditLogInput{
				requestID: reqID, operationID: meta.operationID, action: meta.action,
				identity: meta.identity, backend: meta.backend, instance: meta.instance,
				reason: meta.reason, tokenHash: actorTokenHashPrefix(r.Header.Get("Authorization")),
				remoteAddr: r.RemoteAddr, outcome: outcome, errorCode: errCode,
				durationMS: time.Since(start).Milliseconds(),
			})
		}()

		if s.token == "" {
			writeAPIError(r, sw, apiErrorSpec{code: "admin_disabled", message: "management API is disabled; set BYRE_ADMIN_TOKEN"})
			return
		}
		if !s.authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeAPIError(r, sw, apiErrorSpec{code: "unauthorized", message: "a valid Bearer token is required"})
			return
		}
		if isWrite && !sameOrigin(r) {
			writeAPIErrorStatus(r, sw, http.StatusForbidden, apiErrorSpec{code: "invalid_request", message: "Origin must match request Host"})
			return
		}
		_, leading, leaderAddr := s.leaderState()
		if !leading {
			s.forwardToLeader(sw, r, leaderAddr)
			return
		}
		next(sw, r, reqID)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *adminService) authorized(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	fields := strings.Fields(auth)
	got := ""
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		got = fields[1]
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func actorTokenHashPrefix(authHeader string) string {
	fields := strings.Fields(authHeader)
	if len(fields) != 2 {
		return ""
	}
	sum := sha256.Sum256([]byte(fields[1]))
	return hex.EncodeToString(sum[:])[:12]
}

func (s *adminService) leaderState() (role string, leading bool, addr string) {
	if s.statsFn != nil {
		st := s.statsFn()
		if st.Leading {
			return "leader", true, st.LeaderAddr
		}
		return "follower", false, st.LeaderAddr
	}
	if s.elector == nil {
		return "standalone", true, ""
	}
	st := s.elector.Stats()
	if st.Leading {
		return "leader", true, st.LeaderAddr
	}
	return "follower", false, st.LeaderAddr
}

func (s *adminService) forwardToLeader(w http.ResponseWriter, r *http.Request, leaderAddr string) {
	if r.Header.Get(forwardedHeader) == "1" {
		writeAPIError(r, w, apiErrorSpec{code: "leader_unavailable", message: "forwarded request did not land on the leader"})
		return
	}
	host, _, err := net.SplitHostPort(leaderAddr)
	if err != nil || host == "" || !isPrivateOrLoopbackHost(host) {
		writeAPIError(r, w, apiErrorSpec{code: "leader_unavailable", message: "no reachable internal leader address is known"})
		return
	}
	target := "http://" + net.JoinHostPort(host, s.healthPort) + r.URL.RequestURI()
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	freq, err := http.NewRequestWithContext(ctx, r.Method, target, r.Body)
	if err != nil {
		writeAPIError(r, w, apiErrorSpec{code: "leader_unavailable", message: "could not build leader request"})
		return
	}
	freq.ContentLength = r.ContentLength
	for _, h := range []string{"Authorization", "Idempotency-Key", "Content-Type"} {
		if v := r.Header.Get(h); v != "" {
			freq.Header.Set(h, v)
		}
	}
	freq.Header.Set(forwardedHeader, "1")
	resp, err := s.client.Do(freq)
	if err != nil {
		writeAPIError(r, w, apiErrorSpec{code: "leader_unavailable", message: "leader did not answer the forwarded request", retryable: true})
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Cache-Control"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func isPrivateOrLoopbackHost(host string) bool {
	if i := strings.LastIndex(host, "%"); i >= 0 {
		host = host[:i]
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return true
	}
	// RFC 6598 carrier-grade NAT range used by some pod overlays.
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return ip.Is4() && cgnat.Contains(ip)
}

func writeJSON(r *http.Request, w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(r *http.Request, w http.ResponseWriter, spec apiErrorSpec) {
	status := statusForErrorCode(spec.code)
	if spec.status != 0 {
		status = spec.status
	}
	writeAPIErrorStatus(r, w, status, spec)
}

func writeAPIErrorStatus(r *http.Request, w http.ResponseWriter, status int, spec apiErrorSpec) {
	if meta, ok := r.Context().Value(ctxMeta).(*auditMeta); ok && meta != nil {
		meta.errorCode = spec.code
	}
	reqID, _ := r.Context().Value(ctxRequestID).(string)
	writeJSON(r, w, status, apiErrorEnvelope{
		RequestID: reqID,
		Error:     apiErrorBody{Code: spec.code, Message: spec.message, Retryable: spec.retryable, Details: spec.details},
	})
}

func statusForErrorCode(code string) int {
	switch code {
	case "admin_disabled", "leader_unavailable", "capacity_exhausted":
		return http.StatusServiceUnavailable
	case "unauthorized":
		return http.StatusUnauthorized
	case "not_found", "operation_not_found":
		return http.StatusNotFound
	case "invalid_request", "invalid_json":
		return http.StatusBadRequest
	case "lease_changed", "pool_target_changed", "active_connections", "unsupported", "idempotency_conflict":
		return http.StatusConflict
	case "backend_error", "release_incomplete":
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

func decodeAdminJSON(w http.ResponseWriter, r *http.Request, dst any) ([]byte, *apiErrorSpec) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return nil, &apiErrorSpec{code: "invalid_request", message: "Content-Type must be application/json"}
	}
	body := http.MaxBytesReader(w, r.Body, maxAdminBodyBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &apiErrorSpec{code: "invalid_request", message: "request body exceeds 16KiB"}
		}
		return nil, &apiErrorSpec{code: "invalid_json", message: "request body must be a valid JSON object with known fields"}
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, &apiErrorSpec{code: "invalid_json", message: "request body must contain exactly one JSON value"}
	}
	canonical, err := json.Marshal(dst)
	if err != nil {
		return nil, &apiErrorSpec{code: "invalid_json", message: "could not canonicalize JSON body"}
	}
	return canonical, nil
}

func validIdempotencyKey(key string) bool {
	if len(key) < 16 || len(key) > 128 {
		return false
	}
	for _, r := range key {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *adminService) runIdempotent(r *http.Request, w http.ResponseWriter, endpoint string, canonical []byte, produce func() (int, any, *apiErrorSpec)) {
	key := r.Header.Get("Idempotency-Key")
	if !validIdempotencyKey(key) {
		writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "Idempotency-Key header must be 16-128 characters"})
		return
	}
	fpRaw := sha256.Sum256(append([]byte(endpoint+"\x00"), canonical...))
	fp := hex.EncodeToString(fpRaw[:])
	for {
		res, state, wait := s.idem.begin(key, fp)
		switch state {
		case idemBusy:
			writeAPIError(r, w, capacityBusySpec("idempotency"))
			return
		case idemConflict:
			writeAPIError(r, w, apiErrorSpec{code: "idempotency_conflict", message: "Idempotency-Key was already used with a different request"})
			return
		case idemReplay:
			writeJSON(r, w, res.status, res.body)
			return
		case idemInFlight:
			select {
			case <-wait:
				continue
			case <-r.Context().Done():
				writeAPIError(r, w, apiErrorSpec{code: "internal_error", message: "request cancelled while waiting for idempotent result"})
				return
			}
		case idemNew:
			status, body, errSpec := produce()
			if errSpec != nil {
				s.idem.abort(key)
				writeAPIError(r, w, *errSpec)
				return
			}
			s.idem.complete(key, idemResult{status: status, body: body})
			writeJSON(r, w, status, body)
			return
		}
	}
}

func (s *adminService) adminCapabilities(w http.ResponseWriter, r *http.Request, _ string) {
	role, _, _ := s.leaderState()
	names := make([]string, 0, len(s.backends))
	for name := range s.backends {
		names = append(names, name)
	}
	sort.Strings(names)
	type backendCap struct {
		Name            string `json:"name"`
		ReleaseBehavior string `json:"release_behavior"`
		CanRebuild      bool   `json:"can_rebuild"`
		CanEditPool     bool   `json:"can_edit_pool"`
		PoolTarget      int    `json:"pool_target"`
	}
	out := make([]backendCap, 0, len(names))
	for _, name := range names {
		drv := s.backends[name]
		_, isStatic := drv.(*backend.Static)
		_, isPooler := drv.(lease.Pooler)
		behavior := "delete_instance"
		if isStatic {
			behavior = "release_lease"
		}
		target, _ := s.mgr.PoolTarget(name)
		out = append(out, backendCap{
			Name: name, ReleaseBehavior: behavior, CanRebuild: !isStatic,
			CanEditPool: isPooler, PoolTarget: target,
		})
	}
	writeJSON(r, w, http.StatusOK, map[string]any{
		"mode":     "manage",
		"role":     role,
		"actions":  map[string]bool{"drain": true},
		"backends": out,
	})
}

type renewRequest struct {
	Identity         string `json:"identity"`
	ExpectedRevision string `json:"expected_revision"`
}

func (s *adminService) resolveForWrite(short string, meta *auditMeta) (string, *apiErrorSpec) {
	if short == "" {
		return "", &apiErrorSpec{code: "invalid_request", message: "identity is required"}
	}
	full, err := s.mgr.ResolveShortIdentity(short)
	if err != nil {
		return "", mapLeaseError(err)
	}
	meta.identity = s.mgr.ShortIdentity(full)
	return full, nil
}

func (s *adminService) renewLease(w http.ResponseWriter, r *http.Request, _ string) {
	meta, _ := r.Context().Value(ctxMeta).(*auditMeta)
	var req renewRequest
	canonical, spec := decodeAdminJSON(w, r, &req)
	if spec != nil {
		writeAPIError(r, w, *spec)
		return
	}
	if req.ExpectedRevision == "" {
		writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "expected_revision is required"})
		return
	}
	s.runIdempotent(r, w, "renew", canonical, func() (int, any, *apiErrorSpec) {
		full, errSpec := s.resolveForWrite(req.Identity, meta)
		if errSpec != nil {
			return 0, nil, errSpec
		}
		ctx, cancel := context.WithTimeout(r.Context(), adminWriteTimeout)
		defer cancel()
		res, err := s.mgr.RenewLease(ctx, full, req.ExpectedRevision)
		if err != nil {
			return 0, nil, mapLeaseError(err)
		}
		return http.StatusOK, map[string]any{
			"identity":      s.mgr.ShortIdentity(full),
			"last_seen":     res.LastSeen.UTC().Format(time.RFC3339Nano),
			"revision":      res.Revision,
			"ttl_seconds":   res.TTLSeconds,
			"grace_seconds": res.GraceSeconds,
		}, nil
	})
}

type releaseRequest struct {
	Identity         string `json:"identity"`
	ExpectedRevision string `json:"expected_revision"`
	Confirmation     string `json:"confirmation"`
	Force            bool   `json:"force"`
}

func (s *adminService) releaseOrRebuild(rebuild bool) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, _ string) {
		meta, _ := r.Context().Value(ctxMeta).(*auditMeta)
		meta.reason = "release"
		action := "release"
		if rebuild {
			meta.reason = "rebuild"
			action = "rebuild"
		}
		var req releaseRequest
		canonical, spec := decodeAdminJSON(w, r, &req)
		if spec != nil {
			writeAPIError(r, w, *spec)
			return
		}
		if req.ExpectedRevision == "" || req.Confirmation == "" || req.Confirmation != req.Identity {
			writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "confirmation must match identity and expected_revision is required"})
			return
		}
		s.runIdempotent(r, w, action, canonical, func() (int, any, *apiErrorSpec) {
			full, errSpec := s.resolveForWrite(req.Identity, meta)
			if errSpec != nil {
				return 0, nil, errSpec
			}
			info, err := s.mgr.CheckRelease(full, req.ExpectedRevision, req.Force)
			if err != nil {
				return 0, nil, mapLeaseError(err)
			}
			meta.identity = info.ShortIdentity
			meta.backend = info.Backend
			meta.instance = info.Instance

			subject := map[string]string{"identity": info.ShortIdentity}
			op, err := s.ops.create(action, subject)
			if err != nil {
				bs := capacityBusySpec("operation")
				return 0, nil, &bs
			}
			meta.async = true
			meta.operationID = op.OperationID
			opID := op.OperationID
			tokenHash := actorTokenHashPrefix(r.Header.Get("Authorization"))
			remoteAddr := r.RemoteAddr
			logger := s.logger
			go func() {
				start := time.Now()
				s.ops.start(opID)
				ctx, cancel := context.WithTimeout(context.Background(), adminWriteTimeout)
				out, releaseErr := s.mgr.ForceRelease(ctx, info.Identity, req.ExpectedRevision, req.Force, s.closeIdentity, action)
				cancel()

				opErr := (*opError)(nil)
				if releaseErr != nil {
					if out.LeaseRemoved && !out.InstanceDeleted {
						opErr = &opError{Code: "release_incomplete", Message: "lease was removed but the backend instance could not be deleted; inspect the backend", Retryable: false}
					} else {
						spec := mapLeaseError(releaseErr)
						opErr = &opError{Code: spec.code, Message: spec.message, Retryable: spec.retryable}
					}
				}
				s.ops.finish(opID, out, opErr)
				outcome, errCode := "success", ""
				if opErr != nil {
					outcome, errCode = "error", opErr.Code
				}
				s.emitAuditWith(logger, auditLogInput{
					requestID: reqIDFromCtx(r), operationID: opID, action: action,
					identity: info.ShortIdentity, backend: info.Backend, instance: info.Instance,
					reason: action, tokenHash: tokenHash, remoteAddr: remoteAddr,
					outcome: outcome, errorCode: errCode, durationMS: time.Since(start).Milliseconds(),
				})
			}()
			return http.StatusAccepted, op, nil
		})
	}
}

type poolTargetRequest struct {
	Backend        string `json:"backend"`
	Target         int    `json:"target"`
	ExpectedTarget int    `json:"expected_target"`
	Confirmation   bool   `json:"confirmation"`
}

func (s *adminService) poolTarget(w http.ResponseWriter, r *http.Request, _ string) {
	meta, _ := r.Context().Value(ctxMeta).(*auditMeta)
	var req poolTargetRequest
	canonical, spec := decodeAdminJSON(w, r, &req)
	if spec != nil {
		writeAPIError(r, w, *spec)
		return
	}
	if req.Backend == "" || !req.Confirmation {
		writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "backend and confirmation:true are required"})
		return
	}
	s.runIdempotent(r, w, "pool-target", canonical, func() (int, any, *apiErrorSpec) {
		meta.backend = req.Backend
		if err := s.mgr.ValidatePoolTarget(req.Backend, req.Target, req.ExpectedTarget); err != nil {
			return 0, nil, mapLeaseError(err)
		}
		op, err := s.ops.create("pool_target", map[string]string{"backend": req.Backend})
		if err != nil {
			bs := capacityBusySpec("operation")
			return 0, nil, &bs
		}
		meta.async = true
		meta.operationID = op.OperationID
		opID := op.OperationID
		tokenHash := actorTokenHashPrefix(r.Header.Get("Authorization"))
		remoteAddr, logger := r.RemoteAddr, s.logger
		go func() {
			start := time.Now()
			s.ops.start(opID)
			ctx, cancel := context.WithTimeout(context.Background(), adminWriteTimeout)
			err := s.mgr.SetPoolTarget(ctx, req.Backend, req.Target, req.ExpectedTarget)
			cancel()
			actualTarget, _ := s.mgr.PoolTarget(req.Backend)
			actualWarm := s.mgr.WarmSize(req.Backend)
			var opErr *opError
			if err != nil {
				se := mapLeaseError(err)
				opErr = &opError{
					Code:      se.code,
					Message:   fmt.Sprintf("pool target adjustment failed (actual target=%d warm=%d): %s", actualTarget, actualWarm, se.message),
					Retryable: se.retryable,
					Details:   map[string]any{"target": actualTarget, "warm": actualWarm},
				}
			}
			s.ops.finish(opID, map[string]any{"backend": req.Backend, "target": actualTarget, "warm": actualWarm}, opErr)
			outcome, errCode := "success", ""
			if opErr != nil {
				outcome, errCode = "error", opErr.Code
			}
			s.emitAuditWith(logger, auditLogInput{
				requestID: reqIDFromCtx(r), operationID: opID, action: "pool_target",
				identity: "", backend: req.Backend, reason: "pool_target", tokenHash: tokenHash,
				remoteAddr: remoteAddr, outcome: outcome, errorCode: errCode,
				durationMS: time.Since(start).Milliseconds(),
			})
		}()
		return http.StatusAccepted, op, nil
	})
}

type drainRequest struct {
	Confirmation string `json:"confirmation"`
}

func (s *adminService) adminDrain(w http.ResponseWriter, r *http.Request, reqID string) {
	var req drainRequest
	canonical, spec := decodeAdminJSON(w, r, &req)
	if spec != nil {
		writeAPIError(r, w, *spec)
		return
	}
	if req.Confirmation != "DRAIN" {
		writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "confirmation must be DRAIN"})
		return
	}
	s.runIdempotent(r, w, "drain", canonical, func() (int, any, *apiErrorSpec) {
		if s.drain != nil {
			s.drain.begin()
		}
		return http.StatusAccepted, map[string]string{"status": "draining", "request_id": reqID}, nil
	})
}

func (s *adminService) legacyDrain(w http.ResponseWriter, r *http.Request, reqID string) {
	// Compatibility alias: still Bearer-protected, now returns the JSON contract. Body is
	// optional, but if supplied it must be the drain JSON with confirmation DRAIN.
	if r.Body != nil && (r.ContentLength != 0) {
		var req drainRequest
		canonical, spec := decodeAdminJSON(w, r, &req)
		if spec != nil {
			// Allow legacy text/plain empty body, reject non-empty non-JSON bodies.
			writeAPIError(r, w, *spec)
			return
		}
		if req.Confirmation != "DRAIN" {
			writeAPIError(r, w, apiErrorSpec{code: "invalid_request", message: "confirmation must be DRAIN"})
			return
		}
		s.runLegacyIdempotent(r, w, canonical, reqID)
		return
	}
	if s.drain != nil {
		s.drain.begin()
	}
	writeJSON(r, w, http.StatusAccepted, map[string]string{"status": "draining", "request_id": reqID})
}

func (s *adminService) runLegacyIdempotent(r *http.Request, w http.ResponseWriter, canonical []byte, reqID string) {
	beginDrain := func() {
		if s.drain != nil {
			s.drain.begin()
		}
	}
	if r.Header.Get("Idempotency-Key") != "" {
		s.runIdempotent(r, w, "legacy-drain", canonical, func() (int, any, *apiErrorSpec) {
			beginDrain()
			return http.StatusAccepted, map[string]string{"status": "draining", "request_id": reqID}, nil
		})
		return
	}
	beginDrain()
	writeJSON(r, w, http.StatusAccepted, map[string]string{"status": "draining", "request_id": reqID})
}

func (s *adminService) getOperation(w http.ResponseWriter, r *http.Request, _ string) {
	op, ok := s.ops.get(r.PathValue("operation_id"))
	if !ok {
		writeAPIError(r, w, apiErrorSpec{code: "operation_not_found", message: "operation not found or expired"})
		return
	}
	writeJSON(r, w, http.StatusOK, op)
}

func mapLeaseError(err error) *apiErrorSpec {
	switch {
	case errors.Is(err, lease.ErrLeaseNotFound):
		return &apiErrorSpec{code: "not_found", message: "lease not found"}
	case errors.Is(err, lease.ErrAmbiguousIdentity):
		return &apiErrorSpec{status: http.StatusConflict, code: "invalid_request", message: "short identity matches more than one lease"}
	case errors.Is(err, lease.ErrLeaseChanged):
		spec := &apiErrorSpec{code: "lease_changed", message: "lease changed before the operation", retryable: true}
		var changed *lease.LeaseChangedError
		if errors.As(err, &changed) && changed.CurrentRevision != "" {
			spec.details = map[string]any{"current_revision": changed.CurrentRevision}
		}
		return spec
	case errors.Is(err, lease.ErrActiveConnections):
		return &apiErrorSpec{code: "active_connections", message: "lease has active SSH connections; use force to interrupt them"}
	case errors.Is(err, lease.ErrPoolUnsupported):
		return &apiErrorSpec{code: "unsupported", message: "backend does not support warm pool changes"}
	case errors.Is(err, lease.ErrPoolTargetChanged):
		return &apiErrorSpec{code: "pool_target_changed", message: "pool target changed before the operation", retryable: true}
	case errors.Is(err, lease.ErrInvalidPoolTarget):
		return &apiErrorSpec{code: "invalid_request", message: "pool target must be between 0 and 100"}
	default:
		return &apiErrorSpec{code: "backend_error", message: err.Error(), retryable: true}
	}
}

type auditLogInput struct {
	requestID, operationID, action, identity, backend, instance, reason string
	tokenHash, remoteAddr, outcome, errorCode                           string
	durationMS                                                          int64
}

func reqIDFromCtx(r *http.Request) string {
	id, _ := r.Context().Value(ctxRequestID).(string)
	return id
}

func (s *adminService) emitAudit(in auditLogInput) {
	s.emitAuditWith(s.logger, in)
}

func (s *adminService) emitAuditWith(logger *slog.Logger, in auditLogInput) {
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("admin_audit",
		"request_id", in.requestID,
		"operation_id", in.operationID,
		"action", in.action,
		"identity", safeAuditShortIdentity(in.identity),
		"backend", in.backend,
		"instance", in.instance,
		"reason", in.reason,
		"actor_token_sha256_prefix12", in.tokenHash,
		"remote_addr", in.remoteAddr,
		"outcome", in.outcome,
		"error_code", in.errorCode,
		"duration_ms", in.durationMS,
	)
}

func safeAuditShortIdentity(id string) string {
	if strings.Contains(id, ":") {
		return id
	}
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}
