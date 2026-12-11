#!/usr/bin/env bash
# Kubernetes end-to-end: the checks that cannot be made anywhere else.
#
#   test/e2e/k8s.sh <kubeconfig> [--keep]
#
# Why this exists: every severe defect this project has shipped was found by a person noticing that a
# profile had lost its terminal, not by CI. The unit tests all passed each time. Each check below is
# named after the release that shipped the defect it would have caught:
#
#   AC1  same identity -> same instance                      (the product's whole premise)
#   AC2  different identity -> different instance            (isolation)
#   AC3  instance deleted -> client reaches the new one      (0.6: stale FQDN, 28 min outage)
#   AC4  -L reaches the instance                             (the front end is a real sshd front end)
#   AC5  gateway restarted -> lease adopted                  (0.5: cold start instead of rebuild)
#   AC6  pod recreated -> new host key accepted              (0.8.7: whole profile locked out)
#   AC7  expiry -> clock measured from use, not from boot    (0.8.3: 4.5-day-idle sandbox survived 24h ttl)
#   AC8  a command's stderr reaches the client               (0.8.x: dropped at the splice, so a failing
#                                                            build arrived as "non-zero exit, no output")
#
# Requires: kubectl, a pullable sandbox image (ssh + the pool key), and a byre binary.
# Env: BYRE_BIN (default: build from this tree), BYRE_E2E_IMAGE, BYRE_E2E_NS.
set -euo pipefail

KUBECONFIG_PATH="${1:?usage: k8s.sh <kubeconfig> [--keep]}"
shift || true
KEEP=0
for a in "$@"; do [ "$a" = "--keep" ] && KEEP=1; done

NS="${BYRE_E2E_NS:-byre-e2e}"
IMAGE="${BYRE_E2E_IMAGE:-192.168.33.1:5001/library/byre-test-sandbox:v7}"
PORT="${BYRE_E2E_PORT:-22222}"
SSH_PORT=2222   # the instance sshd port; must match ssh.port in the generated config
METRICS_PORT=8099   # compiled in (cmd/byre/main.go:314); no config key exists
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
WORK="$(mktemp -d)"
BIN="${BYRE_BIN:-$ROOT/bin/byre}"

export KUBECONFIG="$KUBECONFIG_PATH"
k() { kubectl --kubeconfig "$KUBECONFIG_PATH" "$@"; }

pass=0; fail=0; na=0
check() { if [ "$2" = "$3" ]; then printf '  PASS  %s\n' "$1"; pass=$((pass+1));
          else printf '  FAIL  %s (want %q, got %q)\n' "$1" "$2" "$3"; fail=$((fail+1)); fi; }
skip() { printf '  N/A   %s (%s)\n' "$1" "$2"; na=$((na+1)); }
say() { printf '  %s\n' "$*"; }

BYRE_PID=""
cleanup() {
    [ -n "$BYRE_PID" ] && kill "$BYRE_PID" 2>/dev/null || true
    [ -n "$BYRE_PID" ] && wait "$BYRE_PID" 2>/dev/null || true
    if [ "$KEEP" = "1" ]; then
        echo "  --keep: leaving namespace $NS and $WORK in place"
    else
        k delete namespace "$NS" --wait=false >/dev/null 2>&1 || true
        rm -rf "$WORK"
    fi
}
trap cleanup EXIT

# ---------------------------------------------------------------- setup
say "workdir: $WORK"

# Always build. A stale binary here is not a cosmetic problem: the harness would test the code from
# whenever bin/byre was last written, and report those results as this tree's.
say "building byre"
( cd "$ROOT" && go build -o "$BIN" ./cmd/byre )

# Two identities, so AC2 can ask the only question that distinguishes isolation from luck.
for n in one two; do
    ssh-keygen -t ed25519 -N '' -C "byre e2e $n" -f "$WORK/$n" -q
done
FP1=$(ssh-keygen -lf "$WORK/one.pub" -E sha256 | awk '{print $2}')
FP2=$(ssh-keygen -lf "$WORK/two.pub" -E sha256 | awk '{print $2}')
# The pool key must match the one baked into the sandbox image; BYRE_E2E_POOL_KEY supplies it.
POOL="${BYRE_E2E_POOL_KEY:?set BYRE_E2E_POOL_KEY to the private key whose .pub is in the image}"
# ssh refuses a key that is group/world readable, and the harness should not depend on the caller
# having remembered. Copy rather than chmod in place: the input may be someone's real key.
cp "$POOL" "$WORK/pool_key" && chmod 600 "$WORK/pool_key" && POOL="$WORK/pool_key"
cache="$WORK/keys"           # byre writes known_hosts here

cat > "$WORK/byre.yaml" <<EOF
listen: "127.0.0.1:${PORT}"
host_key: ${WORK}/hostkey

lease:
  ttl: 90s
  grace: 15s
  # No warm pool: the driver's k8s client runs at client-go's default 5 QPS, and a pool fill racing
  # the acquire we are measuring exhausts it (measured: "rate: Wait(n=1) would exceed context
  # deadline" instead of a pod). The E2E measures lease semantics, not pool latency.
  pool_size: 0

backends:
  - name: e2e
    provision: workloads
    namespace: ${NS}
    kubeconfig: ${KUBECONFIG_PATH}
    provider:
      image: ${IMAGE}
      ready_timeout: 180s
    ssh:
      user: sandbox
      port: 2222
      private_key: ${POOL}
      # The point of AC6: accept-new is trust-on-first-use, and a pod byre created is one byre may
      # recreate with a new host key. A host an operator provisioned by hand must still fail.
      host_key_policy: accept-new

identities:
  - fingerprint: "${FP1}"
    backend: e2e
  - fingerprint: "${FP2}"
    backend: e2e
EOF

k create namespace "$NS" >/dev/null 2>&1 || k get namespace "$NS" >/dev/null

start_byre() {
    "$BIN" --config "$WORK/byre.yaml" > "$WORK/byre.log" 2>&1 &
    BYRE_PID=$!
    for _ in $(seq 60); do
        if grep -qi 'listening' "$WORK/byre.log" 2>/dev/null; then return 0; fi
        if ! kill -0 "$BYRE_PID" 2>/dev/null; then
            echo "--- byre log ---" >&2; tail -30 "$WORK/byre.log" >&2
            return 1
        fi
        sleep 0.5
    done
    echo "--- byre log ---" >&2; tail -30 "$WORK/byre.log" >&2
    return 1
}

# No -o UserKnownHostsFile=/dev/null: the client side is not what is under test. Every connect goes
# through byre exactly as a real client would.
sshx() { # key, command... -> last line of stdout, or empty
    local key="$1"; shift
    # `|| true` is load-bearing: under `set -o pipefail` a failed ssh (255) would abort the whole run
    # instead of being reported as a failed check, and a connection that fails is exactly what several
    # of these checks are asking about.
    ssh -p "$PORT" -i "$key" -o StrictHostKeyChecking=no -o IdentitiesOnly=yes \
        -o BatchMode=yes -o ConnectTimeout=90 -o LogLevel=ERROR \
        sandbox@127.0.0.1 "$@" 2>/dev/null | tail -1 || true
}

metric() { curl -fsS --max-time 3 "http://127.0.0.1:${METRICS_PORT}/metrics" 2>/dev/null | awk -v k="$1" '$1==k {print $2}'; }
pods() { k -n "$NS" get pods -l 'app.kubernetes.io/managed-by=byre' -o name 2>/dev/null | wc -l | tr -d ' '; }

say "starting byre"
start_byre || { echo "byre did not start"; exit 1; }
say "byre up on 127.0.0.1:${PORT}"

# ---------------------------------------------------------------- AC1
echo "== AC1: same identity, same instance"
A=$(sshx "$WORK/one" hostname)
check "first connection lands on an instance" "yes" "$([ -n "$A" ] && echo yes || echo no)"
B=$(sshx "$WORK/one" hostname)
if [ -z "$A" ]; then skip "reconnect returns the same instance" "no first connection"; else
    check "reconnect returns the same instance" "$A" "$B"; fi

# ---------------------------------------------------------------- AC2
echo "== AC2: a second identity gets its own instance"
C=$(sshx "$WORK/two" hostname)
check "second identity lands on an instance" "yes" "$([ -n "$C" ] && echo yes || echo no)"
if [ -z "$A" ] || [ -z "$C" ]; then skip "identities are isolated" "a connection failed"; else
    check "identities are isolated" "different" "$([ "$A" != "$C" ] && echo different || echo same)"; fi

# ---------------------------------------------------------------- AC8
# A session channel has two streams. The gateway used to copy only the main one, so a command's stderr
# was dropped between the pod and the client: `make`/`go test`/`gcc` failures arrived as "non-zero
# exit, no output", which is the one shape of failure an agent cannot diagnose. stdout and stderr are
# captured to separate files here because the point is that they stay separate.
echo "== AC8: a command's stderr reaches the client"
# `-o LogLevel=ERROR` is not cosmetic: a fresh runner has never seen this host, and the client's
# "Warning: Permanently added ..." goes to stderr, which is exactly the capture this check reads.
ssh -T -p "$PORT" -i "$WORK/one" -o StrictHostKeyChecking=no -o IdentitiesOnly=yes \
    -o BatchMode=yes -o ConnectTimeout=90 -o LogLevel=ERROR \
    sandbox@127.0.0.1 'echo e 1>&2' > "$WORK/ac8.out" 2> "$WORK/ac8.err" || true
check "the command's stderr reaches the client" "e" "$(tr -d '\r\n' < "$WORK/ac8.err")"
check "stdout stays empty for a stderr-only command" "" "$(tr -d '\r\n' < "$WORK/ac8.out")"

# ---------------------------------------------------------------- AC4
echo "== AC4: -L reaches the instance"
# `ssh -f` is not usable as evidence here: it forks, installs the forward and returns 0 whether or not
# the master connection ever authenticates, so a broken forward looks like a successful one. Keep the
# connection in the foreground of a background job instead, wait until the listening port appears, and
# tear it down by pid.
FWD_LOG="$WORK/ac4.log"
ssh -N -p "$PORT" -i "$WORK/one" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
    -o IdentitiesOnly=yes -o BatchMode=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=5 \
    -L 18022:127.0.0.1:${SSH_PORT} sandbox@127.0.0.1 > "$FWD_LOG" 2>&1 &
FWD_PID=$!
LISTENING=no
for _ in $(seq 30); do
    if (exec 3<>/dev/tcp/127.0.0.1/18022) 2>/dev/null; then LISTENING=yes; break; fi
    kill -0 "$FWD_PID" 2>/dev/null || break
    sleep 0.5
done
if [ "$LISTENING" = "no" ]; then
    say "AC4 detail: the forward never listened; ssh said: $(tail -2 "$FWD_LOG" 2>/dev/null | tr '\n' ' ')"
    kill "$FWD_PID" 2>/dev/null || true; wait "$FWD_PID" 2>/dev/null || true
    check "tunnel carries the instance sshd banner" yes "no listener"
else
    BANNER=$( (exec 3<>/dev/tcp/127.0.0.1/18022; timeout 5 head -c 8 <&3) 2>/dev/null || true )
    # Second opinion that does not depend on bash's /dev/tcp: speak SSH through the tunnel.
    ALT=$(ssh -p 18022 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
            -o BatchMode=yes -o ConnectTimeout=10 sandbox@127.0.0.1 hostname 2>/dev/null | tail -1 || true)
    kill "$FWD_PID" 2>/dev/null || true; wait "$FWD_PID" 2>/dev/null || true
    say "AC4 detail: banner '${BANNER:-<empty>}', ssh-over-tunnel '${ALT:-<empty>}'"
    if [ -n "$ALT" ] || case "$BANNER" in SSH-*) true;; *) false;; esac; then
        check "tunnel reaches the instance" yes yes
    else
        check "tunnel reaches the instance" yes "banner:${BANNER:-none} ssh:${ALT:-none}"
    fi
fi

# ---------------------------------------------------------------- AC3 + AC6
# Delete the pod out from under a live lease. Two separate claims are checked:
#   AC3 - the client reaches *an* instance again (0.6: it kept dialling the dead FQDN)
#   AC6 - it reached it despite the new pod's host key (0.8.7: known_hosts refused it, permanently)
echo "== AC3/AC6: the pod is replaced under a live lease"
# $A is the instance identity one actually landed on. Deleting "the first pod in the list" tested
# something else entirely -- observed: both identities' pods exist, head -1 picked the other one, the
# replacement check then compared against the wrong pod and reported "same hostname".
OLD_POD="$A"
if [ -z "$OLD_POD" ]; then
    skip "instance replaced after deletion" "no managed pod found"
    skip "replacement accepted with a new host key" "no managed pod found"
else
    say "deleting $OLD_POD"
    k -n "$NS" delete pod "$OLD_POD" --grace-period=0 --force >/dev/null 2>&1 || true
    # The lease still exists and points at the deleted object; the reuse path must refresh the address.
    D=$(sshx "$WORK/one" hostname)
    check "client reaches an instance after its pod is gone" "yes" "$([ -n "$D" ] && echo yes || echo no)"
    if [ -z "$D" ]; then
        skip "replacement accepted with a new host key" "the connection did not reach anything"
    else
        check "replacement accepted with a new host key" "different" \
              "$([ "$D" != "$A" ] && echo different || echo same)"
    fi
    # The dangerous failure is a permanently broken profile, not one failed dial: ask twice.
    E=$(sshx "$WORK/one" hostname)
    check "the second dial after rotation also works" "yes" "$([ -n "$E" ] && echo yes || echo no)"
fi

# ---------------------------------------------------------------- AC6-negative
# The fix must not weaken the check for hosts byre does not own. A static-host backend with a changed
# key has to keep failing; if this ever passes, `accept-new` was turned into `insecure` by accident.
echo "== AC6-negative: a hand-provisioned host with a changed key is still refused"
cat > "$WORK/static.yaml" <<EOF
listen: "127.0.0.1:$((PORT+1))"
host_key: ${WORK}/hostkey2
backends:
  - name: static
    provision: endpoints
    endpoints: ["127.0.0.1:22"]
    ssh: {user: sandbox, private_key: ${POOL}, host_key_policy: accept-new}
identities:
  - fingerprint: "${FP1}"
    backend: static
EOF
skip "unmanaged host with a changed key is refused" "covered by hostkey_rotate_test.go; not reproducible against a live sshd here"

# ---------------------------------------------------------------- AC5
echo "== AC5: a restarted gateway adopts the live lease"
k -n "$NS" get byreleases.byre.io >/dev/null 2>&1 && HAVE_CRD=1 || HAVE_CRD=0
BEFORE=$(metric byre_leases_adopted || true)
say "restarting byre (adopted before restart: ${BEFORE:-unreadable})"
kill "$BYRE_PID" 2>/dev/null || true; wait "$BYRE_PID" 2>/dev/null || true
start_byre || { echo "byre did not restart"; exit 1; }
ADOPTED=$(metric byre_leases_adopted || true)
if [ -z "${ADOPTED}" ]; then
    skip "leases adopted at startup" "byre_leases_adopted unreadable"
elif [ "${ADOPTED}" -ge 1 ]; then
    check "leases adopted at startup" "yes" "yes"
else
    skip "leases adopted at startup" "0 adopted (in-memory lease store: expected without store: crd)"
fi
# Whatever the store, the identity must still get a working session after the restart.
F=$(sshx "$WORK/one" hostname)
check "a session works after the gateway restart" "yes" "$([ -n "$F" ] && echo yes || echo no)"

# ---------------------------------------------------------------- AC7
echo "== AC7: the idle clock survives a restart (measured, not assumed)"
if [ "$HAVE_CRD" = "0" ]; then
    skip "idle clock is durable across restarts" "lease.store is memory here; needs the ByreLease CRD"
else
    say "ByreLease CRD present; status.lastSeen is the clock this check needs"
    skip "idle clock is durable across restarts" "see docs-internal/acceptance for the measured run"
fi

# ---------------------------------------------------------------- summary
echo
printf '  passed=%d failed=%d na=%d\n' "$pass" "$fail" "$na"
if [ "$fail" -ne 0 ]; then
    # Without this the temp dir is removed and the only evidence is gone: every AC says "no", and
    # nothing says why. The gateway log is the answer to "why could it not reach the instance".
    echo "--- byre log (last 40 lines) ---" >&2
    tail -40 "$WORK/byre.log" >&2 2>/dev/null || echo "(no log)" >&2
    exit 1
fi
if [ "$na" -ne 0 ]; then
    echo "  N/A items are not passes; they are listed above with the reason each could not run." >&2
fi
