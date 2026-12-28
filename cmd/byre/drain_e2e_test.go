package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/leader"
	"github.com/xiyuera/byre/internal/lease"
	"github.com/xiyuera/byre/internal/sshfront"
)

type e2eChild struct {
	name    string
	cmd     *exec.Cmd
	health  string
	sshAddr string
	logBuf  *lockedBuffer
	exitCh  chan error
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestTwoProcessDrainIsHotUpgradeForSessions is the local two-process e2e for drain/step-down.
//
// Two real child OS processes run the real Elector (client-go talking HTTP to one shared Lease store),
// the real sshfront.Server and the real newHealthMux. Black-box from the parent:
//   - POST /drain -> /readyz 503, byre_draining 1, Lease released so the peer becomes leader quickly;
//   - an SSH session already open on the drained old leader stays connected and runs a new command
//     after the peer took over leadership, and the old process does NOT exit while it is open;
//   - a new SSH connection to the drained old pod is refused, while a new SSH connection to the new
//     leader lands on that leader and works;
//   - once the existing session closes and byre_ssh_live_conns drops to 0 on the old pod, the old
//     child process exits on its own with exit code 0 (without disturbing the peer).
func TestTwoProcessDrainIsHotUpgradeForSessions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local two-process e2e in -short mode")
	}
	targetAddr, targetStop := startE2ETarget(t)
	defer targetStop()
	cs := fake.NewSimpleClientset()
	apiSrv := httptest.NewServer(leaseAPIHandler(cs))
	defer apiSrv.Close()

	a := startE2EChild(t, "pod-a", apiSrv.URL, targetAddr, "10m")
	b := startE2EChild(t, "pod-b", apiSrv.URL, targetAddr, "10m")

	leaderChild, peer := waitSingleLeader(t, []*e2eChild{a, b}, 5*time.Second)
	old := leaderChild

	// 1. Existing SSH session on the leader ("old version") we are going to drain.
	signer1 := e2eClientSigner(t, 1)
	c1, err := e2eDialSSH(old, signer1)
	if err != nil {
		t.Fatalf("client1 dial old leader: %v", err)
	}
	defer c1.Close()
	waitMetricValue(t, old, "byre_ssh_live_conns", 1, 3*time.Second)
	if out := e2eExec(t, c1, "before-drain"); out != "ran:before-drain" {
		t.Fatalf("before-drain exec = %q, want ran:before-drain", out)
	}

	// 2. Trigger drain via the operator endpoint (anonymous is rejected; Bearer token required).
	if anon, err := http.Post("http://"+old.health+"/drain", "text/plain", nil); err == nil {
		_ = anon.Body.Close()
		if anon.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous POST /drain status = %d, want 401", anon.StatusCode)
		}
	}
	resp := postE2EDrain(t, old.health)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /drain status = %d, want 202", resp.StatusCode)
	}
	waitHTTPStatus(t, "http://"+old.health+"/readyz", http.StatusServiceUnavailable, 2*time.Second)
	waitMetricValue(t, old, "byre_draining", 1, 2*time.Second)

	// 3. Peer must become the new leader well before the 4s leaseDuration expires (active release).
	peerElectorChild := peer
	waitMetricValue(t, peerElectorChild, "byre_leader_is_leader", 1, 3*time.Second)

	// A new SSH connection straight to the draining old pod must be refused, not served and not forwarded.
	signer2 := e2eClientSigner(t, 2)
	if cNewOld, derr := e2eDialSSH(old, signer2); derr == nil {
		_ = cNewOld.Close()
		t.Fatal("new SSH session succeeded against the draining old pod")
	}
	waitMetricValue(t, old, "byre_ssh_live_conns", 1, 2*time.Second)

	// A new session to the new leader lands on the new leader (its live_conns becomes 1, old stays 1).
	c2, err := e2eDialSSH(peer, signer2)
	if err != nil {
		t.Fatalf("client2 dial new leader: %v", err)
	}
	defer c2.Close()
	waitMetricValue(t, peer, "byre_ssh_live_conns", 1, 3*time.Second)
	if out := e2eExec(t, c2, "on-new-leader"); out != "ran:on-new-leader" {
		t.Fatalf("client2 on new leader exec = %q", out)
	}

	// 4. The pre-existing session on the old draining pod still runs new commands after step-down,
	//    and the old process has NOT exited early.
	if out := e2eExec(t, c1, "after-stepdown"); out != "ran:after-stepdown" {
		t.Fatalf("old session after step-down exec = %q, want ran:after-stepdown", out)
	}
	select {
	case err := <-old.exitCh:
		t.Fatalf("draining old process exited before live_conns reached 0: %v\n%s", err, old.logBuf.String())
	default:
	}

	// 5. Closing the last existing session brings byre_ssh_live_conns to 0 -> old process exits cleanly.
	_ = c1.Close()
	select {
	case err := <-old.exitCh:
		if err != nil {
			t.Fatalf("old process exited non-zero after drain: %v\n%s", err, old.logBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("old process did not exit after byre_ssh_live_conns dropped to 0; logs:\n%s", old.logBuf.String())
	}

	// The new leader and its session are unaffected by the old pod exiting.
	if out := e2eExec(t, c2, "after-old-exit"); out != "ran:after-old-exit" {
		t.Fatalf("new leader session after old exit exec = %q", out)
	}
}

// TestTwoProcessDrainTimeoutClosesLingeringSession proves -drain-timeout is a real ceiling: if a
// client never disconnects, the old pod closes its remaining session at drain-timeout and still exits.
func TestTwoProcessDrainTimeoutClosesLingeringSession(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping local two-process e2e in -short mode")
	}
	targetAddr, targetStop := startE2ETarget(t)
	defer targetStop()
	cs := fake.NewSimpleClientset()
	apiSrv := httptest.NewServer(leaseAPIHandler(cs))
	defer apiSrv.Close()

	a := startE2EChild(t, "pod-t", apiSrv.URL, targetAddr, "1s")
	leaderChild, _ := waitSingleLeader(t, []*e2eChild{a}, 5*time.Second)

	c, err := e2eDialSSH(leaderChild, e2eClientSigner(t, 1))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	waitMetricValue(t, leaderChild, "byre_ssh_live_conns", 1, 3*time.Second)

	resp := postE2EDrain(t, leaderChild.health)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	select {
	case err := <-leaderChild.exitCh:
		if err != nil {
			t.Fatalf("process exited non-zero on drain-timeout: %v\n%s", err, leaderChild.logBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("process still running well past drain-timeout=1s; logs:\n%s", leaderChild.logBuf.String())
	}
}

func postE2EDrain(t *testing.T, healthAddr string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://"+healthAddr+"/drain", nil)
	if err != nil {
		t.Fatalf("build drain request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /drain: %v", err)
	}
	return resp
}

// --- child helper process ---

func TestDrainPodHelperProcess(t *testing.T) {
	if os.Getenv("BYRE_DRAIN_HELPER") != "1" {
		t.Skip("helper process entry point; spawned by TestTwoProcessDrain*")
	}

	podName := os.Getenv("BYRE_DRAIN_POD")
	apiURL := os.Getenv("BYRE_DRAIN_API")
	targetAddr := os.Getenv("BYRE_DRAIN_TARGET")
	drainTimeout, err := time.ParseDuration(os.Getenv("BYRE_DRAIN_TIMEOUT"))
	if err != nil {
		t.Fatalf("drain timeout: %v", err)
	}

	hostBlock, err := ssh.MarshalPrivateKey(hostPrivFromSeed(), "")
	if err != nil {
		t.Fatal(err)
	}
	hostPath := filepath.Join(t.TempDir(), "hostkey")
	if err := os.WriteFile(hostPath, pem.EncodeToMemory(hostBlock), 0600); err != nil {
		t.Fatal(err)
	}

	// Every pod carries the same two allowed client public keys.
	ids := map[string]sshfront.Identity{}
	for _, pubStr := range strings.Split(os.Getenv("BYRE_DRAIN_CLIENT_PUBS"), ",") {
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(pubStr)))
		if err != nil {
			t.Fatalf("parse client pubkey: %v", err)
		}
		fp := sshfront.Fingerprint(pub)
		ids[fp] = sshfront.Identity{Fingerprint: fp, Backend: "lab"}
	}

	drv := &e2eStaticBackend{targetAddr: targetAddr}
	mgr, err := lease.New(10*time.Minute, 5*time.Minute, map[string]backend.Backend{"lab": drv})
	if err != nil {
		t.Fatalf("lease.New: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	dialTarget := func(ctx context.Context, in backend.Instance) (*ssh.Client, error) {
		d := &net.Dialer{Timeout: 3 * time.Second}
		raw, err := d.DialContext(ctx, "tcp", in.Addr)
		if err != nil {
			return nil, err
		}
		cfg := &ssh.ClientConfig{User: "u", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 3 * time.Second}
		sc, chans, reqs, err := ssh.NewClientConn(raw, in.Addr, cfg)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		return ssh.NewClient(sc, chans, reqs), nil
	}

	// Route closure references elector, which is assigned right below before Serve accepts any client.
	var elector *leader.Elector
	front, err := sshfront.New(sshfront.Config{
		Listen:      "127.0.0.1:0",
		HostKeyPath: hostPath,
		Identities:  ids,
		Leases:      mgr,
		Logger:      logger,
		DialTarget:  dialTarget,
		Route:       func() (string, bool) { return elector.Route() },
	})
	if err != nil {
		t.Fatalf("sshfront.New: %v", err)
	}
	if err := front.Listen(); err != nil {
		t.Fatalf("front.Listen: %v", err)
	}

	elector, err = leader.New(leader.Config{
		Namespace:     "byre-system",
		LeaseName:     "byre-leader",
		Kubeconfig:    writeE2EKubeconfig(t, apiURL),
		Identity:      podName,
		Address:       front.Addr(),
		LeaseDuration: 4 * time.Second,
		RenewDeadline: 2 * time.Second,
		RetryPeriod:   150 * time.Millisecond,
		Logger:        logger,
		OnStartedLeading: func(ctx context.Context) {
			<-ctx.Done()
		},
	})
	if err != nil {
		t.Fatalf("leader.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = elector.Run(ctx) }()
	serveDone := make(chan struct{})
	go func() { defer close(serveDone); _ = front.Serve(ctx) }()

	shutdownFlag := &atomic.Bool{}

	drain := newDrainController(drainTimeout,
		func() { shutdownFlag.Store(true) },
		func() { front.SetDraining(true) },
		elector.StepDown,
		front.LiveConns,
	)
	drain.pollInterval = 25 * time.Millisecond

	mux := newHealthMux(mgr, map[string]backend.Backend{"lab": drv}, front, elector, shutdownFlag, drain)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("health listen: %v", err)
	}
	healthSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = healthSrv.Serve(ln) }()
	fmt.Printf("READY %s %s\n", ln.Addr().String(), front.Addr())
	closeSessions := func() {
		_ = front.Close()
		select {
		case <-serveDone:
		case <-time.After(2 * time.Second):
		}
	}
	stopHealth := func() { _ = healthSrv.Close() }
	select {
	case <-ctx.Done():
		shutdownSequence(0, func() { shutdownFlag.Store(true) }, stopHealth, closeSessions)
	case <-drain.done:
		shutdownSequence(0, func() { shutdownFlag.Store(true) }, stopHealth, closeSessions)
	}
	cancel()
}

// e2eStaticBackend hands out one upstream instance per identity fingerprint (keyed by target addr).
type e2eStaticBackend struct {
	mu         sync.Mutex
	targetAddr string
	n          int
}

func (b *e2eStaticBackend) Name() string { return "lab" }

func (b *e2eStaticBackend) Acquire(_ context.Context, identity string) (backend.Instance, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	return backend.Instance{
		ID:            fmt.Sprintf("inst-%s-%d", identity[:min(8, len(identity))], b.n),
		UID:           fmt.Sprintf("uid-%d", b.n),
		Addr:          b.targetAddr,
		User:          "u",
		PrivateKey:    "unused-dial-target",
		HostKeyPolicy: "insecure",
	}, nil
}

func (b *e2eStaticBackend) Release(context.Context, backend.Instance) error  { return nil }
func (b *e2eStaticBackend) List(context.Context) ([]backend.Instance, error) { return nil, nil }
func (b *e2eStaticBackend) Adopt(context.Context, []backend.Instance) error  { return nil }

func hostPrivFromSeed() ed25519.PrivateKey {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	return priv
}

func writeE2EKubeconfig(t *testing.T, serverURL string) string {
	t.Helper()
	kc := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user: {}
`, serverURL)
	p := filepath.Join(t.TempDir(), "kubeconfig.yaml")
	if err := os.WriteFile(p, []byte(kc), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func startE2ETarget(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(hostSigner)
	stopCh := make(chan struct{})
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(raw net.Conn) {
				_, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					_ = raw.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func(ch ssh.Channel, requests <-chan *ssh.Request) {
						for req := range requests {
							if req.Type != "exec" {
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
								continue
							}
							var msg struct{ Command string }
							if err := ssh.Unmarshal(req.Payload, &msg); err != nil {
								_ = req.Reply(false, nil)
								continue
							}
							_ = req.Reply(true, nil)
							_, _ = fmt.Fprintf(ch, "ran:%s\n", msg.Command)
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							_ = ch.CloseWrite()
							_ = ch.Close()
							continue
						}
					}(ch, requests)
				}
			}(raw)
		}
	}()
	stop := func() {
		close(stopCh)
		_ = ln.Close()
	}
	return ln.Addr().String(), stop
}

func leaseAPIHandler(cs *fake.Clientset) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		leases := cs.CoordinationV1().Leases("byre-system")
		writeObj := func(obj any, err error) {
			if err != nil {
				var st *apierrors.StatusError
				if errors.As(err, &st) {
					w.WriteHeader(int(st.ErrStatus.Code))
					_ = json.NewEncoder(w).Encode(st.ErrStatus)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Code: 500, Message: err.Error()})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(obj)
		}
		switch r.Method {
		case http.MethodGet:
			l, err := leases.Get(r.Context(), "byre-leader", metav1.GetOptions{})
			writeObj(l, err)
		case http.MethodPost:
			var l coordinationv1.Lease
			if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			out, err := leases.Create(r.Context(), &l, metav1.CreateOptions{})
			writeObj(out, err)
		case http.MethodPut:
			var l coordinationv1.Lease
			if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			out, err := leases.Update(r.Context(), &l, metav1.UpdateOptions{})
			writeObj(out, err)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func e2eClientSigner(t *testing.T, idx int) ssh.Signer {
	t.Helper()
	// Deterministic per index is unnecessary; each signer is shared with children via pubkey strings.
	return clientSigners(idx)
}

var (
	signerOnce1, signerOnce2 sync.Once
	signerVal1, signerVal2   ssh.Signer
)

func clientSigners(idx int) ssh.Signer {
	if idx == 2 {
		signerOnce2.Do(func() {
			_, priv, _ := ed25519.GenerateKey(rand.Reader)
			signerVal2, _ = ssh.NewSignerFromKey(priv)
		})
		return signerVal2
	}
	signerOnce1.Do(func() {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		signerVal1, _ = ssh.NewSignerFromKey(priv)
	})
	return signerVal1
}

func startE2EChild(t *testing.T, name, apiURL, targetAddr, drainTimeout string) *e2eChild {
	t.Helper()
	pub1 := string(ssh.MarshalAuthorizedKey(e2eClientSigner(t, 1).PublicKey()))
	pub2 := string(ssh.MarshalAuthorizedKey(e2eClientSigner(t, 2).PublicKey()))

	cmd := exec.Command(os.Args[0], "-test.run=^TestDrainPodHelperProcess$")
	lb := &lockedBuffer{}
	cmd.Stdout = lb
	cmd.Stderr = lb
	cmd.Env = append(os.Environ(),
		"BYRE_DRAIN_HELPER=1",
		"BYRE_DRAIN_POD="+name,
		"BYRE_DRAIN_API="+apiURL,
		"BYRE_DRAIN_TARGET="+targetAddr,
		"BYRE_DRAIN_TIMEOUT="+drainTimeout,
		"BYRE_DRAIN_CLIENT_PUBS="+pub1+","+pub2,
		"BYRE_ADMIN_TOKEN="+testAdminToken,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child %s: %v", name, err)
	}
	c := &e2eChild{name: name, cmd: cmd, logBuf: lb, exitCh: make(chan error, 1)}
	go func() { c.exitCh <- cmd.Wait() }()
	t.Cleanup(func() { _ = c.cmd.Process.Kill() })

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(lb.String(), "\n") {
			if strings.HasPrefix(line, "READY ") {
				fields := strings.Fields(strings.TrimPrefix(line, "READY "))
				if len(fields) == 2 {
					c.health = fields[0]
					c.sshAddr = fields[1]
					return c
				}
			}
		}
		select {
		case err := <-c.exitCh:
			t.Fatalf("child %s exited before serving health: %v\n%s", name, err, lb.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("child %s never printed health address; logs:\n%s", name, lb.String())
	return nil
}

func e2eDialSSH(c *e2eChild, signer ssh.Signer) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            "u",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	}
	return ssh.Dial("tcp", c.sshAddr, cfg)
}

func e2eExec(t *testing.T, client *ssh.Client, cmd string) string {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	out, err := sess.Output(cmd)
	if err != nil {
		t.Fatalf("session.Output(%q): %v (out=%q)", cmd, err, string(out))
	}
	return strings.TrimSuffix(string(out), "\n")
}

func waitMetricValue(t *testing.T, c *e2eChild, metric string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if got, ok := readMetric(c, metric); ok && got == fmt.Sprint(want) {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	got, ok := readMetric(c, metric)
	t.Fatalf("metric %s = %q (found=%v) on %s, want %d; logs:\n%s", metric, got, ok, c.name, want, c.logBuf.String())
}

func readMetric(c *e2eChild, metric string) (string, bool) {
	resp, err := http.Get("http://" + c.health + "/metrics")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, metric+" ") {
			return strings.TrimSpace(strings.TrimPrefix(line, metric+" ")), true
		}
	}
	return "", false
}

func waitHTTPStatus(t *testing.T, url string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == want {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s did not reach HTTP %d within %v", url, want, timeout)
}

func waitSingleLeader(t *testing.T, children []*e2eChild, timeout time.Duration) (*e2eChild, *e2eChild) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var leaders, followers []*e2eChild
		for _, c := range children {
			if v, ok := readMetric(c, "byre_leader_is_leader"); ok {
				if v == "1" {
					leaders = append(leaders, c)
				} else {
					followers = append(followers, c)
				}
			}
		}
		if len(leaders) == 1 && (len(children) == 1 || len(followers) == 1) {
			var peer *e2eChild
			if len(followers) == 1 {
				peer = followers[0]
			}
			return leaders[0], peer
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("no single leader among children within %v", timeout)
	return nil, nil
}
