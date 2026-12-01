#!/usr/bin/env bash
# verify-sandbox-lease-and-labels.sh -- read-only acceptance checks for t_a1c85966.
#
# Two defects are checked:
#   A. a sandbox pod could not say whose it was (every pod carried hermes.profile=default);
#   B. the idle clock was not durable, so a lease never expired while byre restarted more often than
#      its ttl.
#
# Access needed (read-only; nothing here writes to the cluster):
#   - sandboxes.agents.x-k8s.io          <-- group "agents", NOT "extensions". The claims live in
#                                            extensions.agents.x-k8s.io; asking for
#                                            sandboxes.extensions.agents.x-k8s.io returns "the server
#                                            doesn't have a resource type" and every check below
#                                            would skip while looking like it ran.
#   - sandboxclaims.extensions.agents.x-k8s.io
#   - byreleases.byre.io
#   - pods (in the sandbox namespace) and configmaps (in byre's namespace)
#
# Exit code is the verdict:
#   0  every check ran and passed
#   1  at least one check failed
#   2  at least one check could not run (missing permission) -- a skipped check is NOT a pass
#
# Usage:
#   KUBECONFIG=/path/to/kubeconfig ./scripts/verify-sandbox-lease-and-labels.sh
# Env:
#   NS=hermes BYRE_NS=byre-system TTL_H=24 GRACE=60 SAMPLE_GAP=330
#
# SAMPLE_GAP is how long the clock-advance check waits between its two samples. byre writes
# status.lastSeen at most once per identity per five minutes, so a shorter window usually reports
# "not proven" rather than a failure. Needs GNU date (Linux).

set -uo pipefail

KUBECTL="${KUBECTL:-kubectl}"
NS="${NS:-hermes}"
BYRE_NS="${BYRE_NS:-byre-system}"
TTL_H="${TTL_H:-24}"
GRACE="${GRACE:-60}"
SAMPLE_GAP="${SAMPLE_GAP:-330}"

for tool in "$KUBECTL" jq date; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool not found in PATH (this script needs GNU date too)"; exit 2; }
done

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

NOW=$(date -u +%s)
HORIZON=$(( NOW - TTL_H * 3600 - GRACE ))

fail_n=0
skip_n=0
fail() { echo "FAIL: $*"; fail_n=$(( fail_n + 1 )); }
skip() { echo "SKIP: $*"; skip_n=$(( skip_n + 1 )); }
note() { echo "      $*"; }

echo "== sandbox lease and label acceptance: ttl=${TTL_H}h grace=${GRACE}s at $(date -u +%FT%TZ)"
echo "   namespace=${NS} byre=${BYRE_NS}"

# ---------------------------------------------------------------- 0. CRD schema
# Without the field the API server prunes every status write and still answers 200: the clock would be
# a silent no-op, which is worse than the original defect because nothing reports it.
echo
echo "-- 0. the installed ByreLease CRD has status.lastSeen"
if "$KUBECTL" explain byreleases.status.lastSeen >/dev/null 2>&1; then
  echo "  ok: the schema carries the field"
else
  fail "ByreLease.status.lastSeen is missing from the installed CRD; apply deploy/crd/byreleases.yaml first (step 0), or every write is pruned silently"
fi

# ---------------------------------------------------------------- shared reads
sandboxes_ok=0
if "$KUBECTL" get sandboxes.agents.x-k8s.io -n "$NS" -o json > "$TMP/sandboxes.json" 2>"$TMP/sandboxes.err"; then
  sandboxes_ok=1
else
  skip "cannot list sandboxes.agents.x-k8s.io: $(head -1 "$TMP/sandboxes.err")"
fi

claims_ok=0
if "$KUBECTL" get sandboxclaims -n "$NS" -o json > "$TMP/claims.json" 2>"$TMP/claims.err"; then
  claims_ok=1
else
  skip "cannot list sandboxclaims: $(head -1 "$TMP/claims.err")"
fi

leases_ok=0
if "$KUBECTL" get byreleases.byre.io -n "$NS" -o json > "$TMP/leases.json" 2>"$TMP/leases.err"; then
  leases_ok=1
else
  skip "cannot list byreleases.byre.io: $(head -1 "$TMP/leases.err")"
fi

# A warm-pool member is a sandbox nobody owns yet by design; it is not an orphan and deleting it only
# makes the controller replace it (and deletes a session if a claim took it a moment earlier).
warm_ok=0
: > "$TMP/warm-names.txt"
if "$KUBECTL" get pods -n "$NS" -l 'agents.x-k8s.io/warm-pool-sandbox' -o json > "$TMP/warm.json" 2>"$TMP/warm.err"; then
  warm_ok=1
  jq -r '.items[].metadata.name' "$TMP/warm.json" | sort -u > "$TMP/warm-names.txt"
else
  skip "cannot list pods to find warm-pool members: $(head -1 "$TMP/warm.err")"
fi

# ---------------------------------------------------------------- 1. idle reaping
echo
echo "-- 1. no sandbox older than ttl+grace whose claim has been idle that long"
if [ "$sandboxes_ok" = 1 ] && [ "$claims_ok" = 1 ]; then
  over=0
  while IFS=$'\x1f' read -r sb created; do
    [ -n "$sb" ] || continue
    created_s=$(date -u -d "$created" +%s 2>/dev/null || echo 0)
    if [ "$created_s" -le 0 ]; then
      note "$sb: unparseable creationTimestamp '$created'"
      continue
    fi
    age=$(( NOW - created_s ))
    [ "$age" -gt $(( TTL_H * 3600 + GRACE )) ] || continue
    over=$(( over + 1 ))

    claim=$(jq -r --arg sb "$sb" '[.items[] | select(.status.sandbox.name == $sb)][0].metadata.name // ""' "$TMP/claims.json")
    if [ -z "$claim" ]; then
      if grep -qx "$sb" "$TMP/warm-names.txt"; then
        note "$sb age=$(( age / 3600 ))h has no claim: warm-pool member, not a lease"
      else
        note "$sb age=$(( age / 3600 ))h has no claim (criterion 2 decides whether it is an orphan)"
      fi
      continue
    fi
    if [ "$leases_ok" != 1 ]; then
      note "$sb age=$(( age / 3600 ))h claim=$claim: no ByreLease read access, idleness unknown"
      continue
    fi
    ident=$(jq -r --arg sb "$sb" '[.items[] | select(.status.sandbox.name == $sb)][0].metadata.annotations["byre.io/identity"] // ""' "$TMP/claims.json")
    if [ -z "$ident" ]; then
      skip "$sb claim=$claim carries no byre.io/identity annotation, so its lease cannot be found"
      continue
    fi
    seen=$(jq -r --arg id "$ident" '[.items[] | select(.spec.identity == $id)][0].status.lastSeen // ""' "$TMP/leases.json")
    if [ -z "$seen" ]; then
      fail "$sb age=$(( age / 3600 ))h claim=$claim: its ByreLease has no status.lastSeen, so the reaper still measures process uptime (see check 0)"
      continue
    fi
    seen_s=$(date -u -d "$seen" +%s 2>/dev/null || echo 0)
    if [ "$seen_s" -le "$HORIZON" ]; then
      fail "$sb age=$(( age / 3600 ))h claim=$claim was last used $seen, older than ttl+grace, and is still running"
    else
      note "$sb age=$(( age / 3600 ))h claim=$claim last used $seen: older than ttl, idle for less than it -- correctly kept"
    fi
  done < <(jq -r '.items[] | [.metadata.name, .metadata.creationTimestamp] | map(if . == null then "" else tostring end) | join("\u001f")' "$TMP/sandboxes.json")
  if [ "$over" -eq 0 ]; then
    echo "  ok: no sandbox is older than ${TTL_H}h+${GRACE}s"
  fi
else
  skip "criterion 1 needs both sandboxes and sandboxclaims"
fi

# ---------------------------------------------------------------- 2. orphans
echo
echo "-- 2. every Sandbox is either claimed or warm capacity"
if [ "$sandboxes_ok" = 1 ] && [ "$claims_ok" = 1 ] && [ "$warm_ok" = 1 ]; then
  { jq -r '.items[].status.sandbox.name // empty' "$TMP/claims.json"; cat "$TMP/warm-names.txt"; } \
    | sort -u > "$TMP/referenced.txt"
  jq -r '.items[].metadata.name' "$TMP/sandboxes.json" | sort -u > "$TMP/all-sandboxes.txt"
  comm -13 "$TMP/referenced.txt" "$TMP/all-sandboxes.txt" > "$TMP/orphans.txt"
  if [ -s "$TMP/orphans.txt" ]; then
    fail "Sandboxes with neither a claim nor a warm-pool pod:"
    sed 's/^/        /' "$TMP/orphans.txt"
  else
    echo "  ok: every Sandbox is claimed or is warm capacity"
  fi
else
  skip "criterion 2 needs sandboxes, sandboxclaims and pods together"
fi

# ---------------------------------------------------------------- 3. pod labels
echo
echo "-- 3. every claim is Ready and its pod says which identity holds it"
# The identity reaches the pod two ways, and both are checked against the claim:
#   label      sandbox.users.io/hermes.profile   <- selectors, `kubectl get -o custom-columns`
#   annotation hermes.profile                    <- the unqualified key runbooks already grep
# A bare hermes.profile LABEL is rejected by the controller (no domain prefix, and then the domain
# allowlist) together with the whole claim: the identity gets no pod at all. That failure mode is why
# this check starts from the claims and requires a Ready pod for each one, instead of walking whatever
# pods happen to exist -- an empty pod list used to print "ok: every pod ..." while nothing was built.
config_ok=0
if "$KUBECTL" -n "$BYRE_NS" get cm byre-config -o jsonpath='{.data.config\.yaml}' > "$TMP/byre-config.yaml" 2>"$TMP/cm.err" \
   && [ -s "$TMP/byre-config.yaml" ]; then
  # Parse without depending on quotes. byre's own config and the ConfigMap in the repo quote values, a
  # hand-written file often does not, and an awk that assumed quotes mapped nothing -- which let an
  # earlier version print "ok" while every pod still said "default".
  awk '
    /^[[:space:]]*-[[:space:]]*fingerprint:/ {
      fp = $0; sub(/^[^:]*:[[:space:]]*/, "", fp); gsub(/"/, "", fp); sub(/[[:space:]]+$/, "", fp); next
    }
    /^[[:space:]]+name:/ {
      n = $0; sub(/^[^:]*:[[:space:]]*/, "", n); gsub(/"/, "", n); sub(/[[:space:]]+$/, "", n)
      if (fp != "" && n != "") print fp "\t" n
    }
  ' "$TMP/byre-config.yaml" > "$TMP/idents.tsv"
  if [ -s "$TMP/idents.tsv" ]; then
    config_ok=1
  else
    skip "no fingerprint/name pair could be parsed out of $BYRE_NS/byre-config; a label check without the map passes vacuously"
  fi
else
  skip "cannot read $BYRE_NS/byre-config: $(head -1 "$TMP/cm.err" 2>/dev/null)"
fi

pods_ok=0
if "$KUBECTL" get pods -n "$NS" -l 'app.kubernetes.io/part-of=hermes-sandbox' -o json \
     > "$TMP/pods.json" 2>"$TMP/pods.err"; then
  pods_ok=1
else
  skip "cannot list sandbox pods: $(head -1 "$TMP/pods.err")"
fi

if [ "$claims_ok" = 1 ] && [ "$pods_ok" = 1 ] && [ "$config_ok" = 1 ]; then
  total=$(jq -r '.items | length' "$TMP/claims.json")
  with_ident=$(jq -r '[.items[] | select((.metadata.annotations["byre.io/identity"] // "") != "")] | length' "$TMP/claims.json")
  echo "  claims=${total} with_identity=${with_ident}"
  if [ "$with_ident" -eq 0 ]; then
    skip "no sandboxclaim carries byre.io/identity, so no pod can be matched to an identity; an empty set is not a pass"
  else
    checked=0
    mismatch=0
    while IFS=$'\x1f' read -r claim uid ident sandbox ready reason message created; do
      [ -n "$claim" ] || continue
      # A rejected claim is not "too new to judge": the controller has already answered and the
      # identity has no sandbox. Name it explicitly so the verdict does not depend on the claim's age
      # (a claim rejected seconds ago used to fall into the "too new" note and pass).
      if [ "$reason" = "InvalidMetadata" ]; then
        fail "$claim was rejected by the sandbox controller (Ready=False reason=InvalidMetadata): ${message:-no message}"
        mismatch=$(( mismatch + 1 ))
        continue
      fi
      if [ -z "$sandbox" ]; then
        created_s=$(date -u -d "$created" +%s 2>/dev/null || echo 0)
        age=$(( created_s > 0 ? NOW - created_s : 0 ))
        if [ "$created_s" -gt 0 ] && [ "$age" -lt 180 ]; then
          note "$claim is ${age}s old and has no sandbox yet (Ready=${ready:-<none>}); too new to judge"
        else
          fail "$claim has had no sandbox for $(( age / 60 ))m (Ready=${ready:-<none>} reason=${reason:-<none>}): ${message:-no message}"
          mismatch=$(( mismatch + 1 ))
        fi
        continue
      fi
      pod=$(jq -r --arg c "$claim" --arg u "$uid" --arg s "$sandbox" '
        [.items[] | select(
            (.metadata.annotations["agents.x-k8s.io/claim-name"] // "") == $c
            or (.metadata.labels["agents.x-k8s.io/claim-uid"] // "") == $u
            or .metadata.name == $s)][0].metadata.name // ""' "$TMP/pods.json")
      if [ -z "$pod" ]; then
        fail "$claim points at sandbox ${sandbox}, but no pod in ${NS} belongs to it (Ready=${ready:-<none>} reason=${reason:-<none>})"
        mismatch=$(( mismatch + 1 ))
        continue
      fi
      if [ "$ready" != "True" ]; then
        fail "$claim has pod ${pod} but is not Ready=True (status=${ready:-<none>} reason=${reason:-<none>}): ${message:-no message}"
        mismatch=$(( mismatch + 1 ))
      fi
      name=$(awk -F'\t' -v fp="$ident" '$1 == fp { print $2; exit }' "$TMP/idents.tsv")
      if [ -z "$name" ]; then
        skip "$claim: identity ${ident:0:12}... is not in $BYRE_NS/byre-config (rotated key?), so the expected value is unknown"
        continue
      fi
      # Read every carrier at once. sandbox.users.io/profile is the key the deployment uses; the
      # other two are accepted so a cluster mid-migration is still judged on the value, not on the
      # spelling. A bare hermes.profile LABEL was the 0.8.5 spelling, which the controller rejects.
      IFS=$'\x1f' read -r prof_label prof_legacy prof_bare prof_ann app < <(jq -r --arg p "$pod" '
        [.items[] | select(.metadata.name == $p)][0] |
        [(.metadata.labels["sandbox.users.io/profile"] // ""),
         (.metadata.labels["sandbox.users.io/hermes.profile"] // ""),
         (.metadata.labels["hermes.profile"] // ""),
         (.metadata.annotations["hermes.profile"] // ""),
         (.metadata.labels["app"] // "")] | map(tostring) | join("\u001f")' "$TMP/pods.json")
      checked=$(( checked + 1 ))
      if [ "$prof_label" != "$name" ] && [ "$prof_legacy" != "$name" ] && [ "$prof_bare" != "$name" ] && [ "$prof_ann" != "$name" ]; then
        fail "$pod says sandbox.users.io/profile='${prof_label}', hermes.profile label='${prof_bare}', annotation='${prof_ann}'; the identity behind ${claim} is ${name}"
        mismatch=$(( mismatch + 1 ))
      else
        note "$pod: ${claim} -> ${name}"
      fi
      if [ "$app" = "sbx-eng" ]; then
        fail "$pod still carries the template constant app=sbx-eng"
        mismatch=$(( mismatch + 1 ))
      fi
    done < <(jq -r '.items[] | [.metadata.name, (.metadata.uid // ""),
        (.metadata.annotations["byre.io/identity"] // ""),
        (.status.sandbox.name // ""),
        ([.status.conditions[]? | select(.type=="Ready")][0].status // ""),
        ([.status.conditions[]? | select(.type=="Ready")][0].reason // ""),
        (([.status.conditions[]? | select(.type=="Ready")][0].message // "") | gsub("\n"; " ")),
        .metadata.creationTimestamp]
        | map(if . == null then "" else tostring end) | join("\u001f")' "$TMP/claims.json")

    # A warm pod belongs to nobody, so a profile label on one is the old constant, not a mismatch.
    if [ "$warm_ok" = 1 ]; then
      while IFS=$'\x1f' read -r wp pl pb; do
        [ -n "$wp" ] || continue
        if [ -n "$pl" ] || [ -n "$pb" ]; then
          fail "$wp is warm capacity but carries profile '${pl:-$pb}': the template still declares a constant, so recreate the pool after removing it"
          mismatch=$(( mismatch + 1 ))
        fi
      done < <(jq -r --rawfile w "$TMP/warm-names.txt" '
        ($w | split("\n") | map(select(. != ""))) as $warm |
        .items[] | select(.metadata.name as $n | $warm | index($n)) |
        [.metadata.name,
         (.metadata.labels["sandbox.users.io/hermes.profile"] // ""),
         (.metadata.labels["hermes.profile"] // "")] | map(tostring) | join("\u001f")' "$TMP/pods.json")
    fi

    if [ "$mismatch" -eq 0 ] && [ "$checked" -gt 0 ]; then
      echo "  ok: ${checked} claim(s) Ready, every pod's profile equals the identity behind its claim"
    elif [ "$mismatch" -eq 0 ]; then
      skip "no claim could be matched to a pod yet (all too new, or no identity map); nothing was proven"
    fi
  fi
else
  skip "criterion 3 needs sandboxclaims, pods and the identity map"
fi

# ---------------------------------------------------------------- 4. durable clock
echo
echo "-- 4. status.lastSeen is written for every lease and moves with use"
if [ "$leases_ok" != 1 ]; then
  skip "criterion 4 needs read access to byreleases.byre.io"
else
  total=$(jq -r '.items | length' "$TMP/leases.json")
  missing=$(jq -r '[.items[] | select((.status.lastSeen // "") == "")] | length' "$TMP/leases.json")
  echo "  leases=${total} without_lastSeen=${missing}"
  if [ "$missing" -ne 0 ]; then
    fail "${missing} of ${total} ByreLeases have no status.lastSeen: the clock is not being persisted (schema pruned? see check 0)"
  fi

  future=0
  while IFS=$'\x1f' read -r name seen; do
    [ -n "$seen" ] || continue
    seen_s=$(date -u -d "$seen" +%s 2>/dev/null || echo 0)
    if [ "$seen_s" -gt $(( NOW + 120 )) ]; then
      fail "$name has status.lastSeen=$seen in the future"
      future=$(( future + 1 ))
    fi
  done < <(jq -r '.items[] | [.metadata.name, (.status.lastSeen // "")] | map(tostring) | join("\u001f")' "$TMP/leases.json")

  # Two samples. A write happens at most once per identity per five minutes, and only when the lease
  # was used in between: a quiet window proves nothing, so it is reported as unproven rather than as a
  # pass. SAMPLE_GAP has to exceed the write interval for this to have a chance to observe anything.
  echo "  sampling status.lastSeen again in ${SAMPLE_GAP}s (byre writes it at most once per 5 minutes)"
  sleep "$SAMPLE_GAP"
  if "$KUBECTL" get byreleases.byre.io -n "$NS" -o json > "$TMP/leases2.json" 2>/dev/null; then
    advanced=0
    while IFS=$'\x1f' read -r id before; do
      after=$(jq -r --arg id "$id" '[.items[] | select(.spec.identity == $id)][0].status.lastSeen // ""' "$TMP/leases2.json")
      if [ -n "$before" ] && [ -n "$after" ] && [ "$before" != "$after" ]; then
        advanced=$(( advanced + 1 ))
      fi
    done < <(jq -r '.items[] | [.spec.identity, (.status.lastSeen // "")] | map(tostring) | join("\u001f")' "$TMP/leases.json")
    if [ "$advanced" -gt 0 ]; then
      echo "  ok: ${advanced} lease(s) advanced status.lastSeen within ${SAMPLE_GAP}s"
    else
      skip "no status.lastSeen advanced in ${SAMPLE_GAP}s; with no new sessions in the window that proves nothing, so it is not a pass -- rerun while the identities are in use"
    fi
  else
    skip "cannot re-read byreleases for the advance sample"
  fi
fi

echo
if [ "$fail_n" -gt 0 ]; then
  echo "RESULT: FAIL (${fail_n} failed, ${skip_n} skipped)"
  exit 1
elif [ "$skip_n" -gt 0 ]; then
  echo "RESULT: INCOMPLETE (${skip_n} skipped, 0 failed) -- a skipped check is not a pass"
  exit 2
fi
echo "RESULT: PASS"
exit 0
