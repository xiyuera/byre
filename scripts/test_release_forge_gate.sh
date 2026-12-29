#!/usr/bin/env bash
# Keep every release.yml step gated before it touches the workspace.
#
# release.yml states the invariant in its header: only ONE forge builds, the other "publishes the
# tag and nothing else", and because Gitea silently ignores step-level `if:`, the only shape that
# works on both forges is every step re-deriving the decision on its first shell line. The checkout
# step takes the same gate and exits WITHOUT CLONING, so on the non-build forge the workspace is
# empty. A step that touches the workspace before its gate therefore fails every tag push there:
# `test -s cmd/byre/web/dist/index.html` ahead of the gate (commit 649cfdb) turned Gitea runs 1432
# (v1.4.0) and 1443 (v1.4.1) red while the releases on GitHub succeeded.
#
# The step bodies are cut out of the workflow file itself (not copied here: a copy drifts), and each
# is checked two ways:
#   1. static: the first executable (non-blank, non-comment) line must open the forge decision,
#      `forge=github`;
#   2. behavioural: the body runs with an empty directory as the workspace, a stripped environment
#      carrying the non-build forge's values, and an empty PATH. A gated body exits 0 without
#      reaching for anything; an ungated one fails (test -s, command-not-found, a stray write).
# Both checks then run against a mutated copy that re-introduces the bug, so a silently broken
# extractor (zero steps seen, zero bodies cut) cannot pass.
set -uo pipefail

repo_dir=$(cd "$(dirname "$0")/.." && pwd)
workflow="$repo_dir/.github/workflows/release.yml"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

[ -f "$workflow" ] || fail "no $workflow"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# The environment a step sees on the non-build forge: a gitea URL, github chosen as the builder,
# and nothing else. Values are deliberately inert (bad token, unreachable host, empty PATH).
forge_env() {
  env -i \
    PATH="$tmp/bin" \
    HOME="$tmp" \
    GITHUB_SERVER_URL="https://gitea.invalid:8443" \
    BUILD_FORGE=github \
    GITHUB_REF_NAME=v0.0.0-gate-selftest \
    GITHUB_REPOSITORY=byre/byre \
    GH_TOKEN=*** GITHUB_TOKEN=*** GITHUB_ACTOR=selftest \
    REGISTRY= REGISTRY_TOKEN=*** REGISTRY_USER=x \
    GITHUB_PATH="$tmp/gh_path" GITHUB_ENV="$tmp/gh_env" GITHUB_OUTPUT="$tmp/gh_out" \
    "$@"
}

# ---------- 1. static: each step opens with the gate ----------
check_static() {
  awk '
    function trim(s) { sub(/^[[:space:]]+/, "", s); sub(/[[:space:]]+$/, "", s); return s }
    /^[[:space:]]*-[[:space:]]+name:[[:space:]]*/ {
      step = trim($0); sub(/^- name: */, "", step); inrun = 0; next
    }
    /^[[:space:]]*run:[[:space:]]*\|[[:space:]]*$/ { inrun = 1; next }
    inrun {
      line = trim($0)
      if (line == "" || line ~ /^#/) next
      inrun = 0
      if (line ~ /^forge=github([[:space:]]|$)/) { ok++; next }
      bad = bad "  step \"" step "\" opens with: " line "\n"
      no++
    }
    END {
      if (no) { printf "%s", bad; exit 1 }
      if (ok < 8) { printf "only %d run-steps inspected, want >= 8\n", ok; exit 1 }
      printf "%d steps open with the gate\n", ok
    }
  ' "$1"
}

# ---------- 2. behavioural: each body skips cleanly on the non-build forge ----------
cut_steps() { # $1 workflow, $2 outdir
  mkdir -p "$2"
  awk -v outdir="$2" '
    function slug(s) { gsub(/[^A-Za-z0-9]+/, "-", s); gsub(/^-+|-+$/, "", s); return s }
    /^[[:space:]]*-[[:space:]]+name:[[:space:]]*/ {
      s = $0; sub(/^[[:space:]]*-[[:space:]]+name:[[:space:]]*/, "", s); step = slug(s); inrun = 0; next
    }
    /^[[:space:]]*run:[[:space:]]*\|[[:space:]]*$/ {
      inrun = 1; n++; file = outdir "/" n "____" step ".sh"; print "" > file; next
    }
    inrun {
      if ($0 ~ /^          /) { print substr($0, 11) > file; next }
      if ($0 ~ /^[[:space:]]*$/) { print "" > file; next }
      inrun = 0; next
    }
  ' "$1"
}

mkdir -p "$tmp/empty" "$tmp/bin"
# PATH stays empty on purpose (a body reaching for git/go/helm/curl is the failure we hunt);
# `timeout` and bash itself are the only two binaries the drive is allowed to see, by full path.
timeout_bin=$(command -v timeout) || fail "no timeout(1) on this runner"
ln -s "$timeout_bin" "$tmp/bin/timeout"
BASH_BIN=$(command -v bash)
cut_steps "$workflow" "$tmp/steps"
nsteps=$(ls "$tmp/steps"/*.sh 2>/dev/null | wc -l)
[ "$nsteps" -ge 8 ] || fail "cut only $nsteps step bodies out of release.yml; the extraction stopped working"
for f in "$tmp/steps"/*.sh; do
  grep -q '[^[:space:]]' "$f" || fail "cut body $(basename "$f") is blank; the extractor produced empty scripts (would pass every check vacuously)"
done

check_static_out=$(check_static "$workflow") || fail "a step opens before the gate:
$check_static_out"

smuggled_run=0
for f in "$tmp"/steps/*.sh; do
  name=$(basename "$f"); name=${name#*____}; name=${name%.sh}
  out=$(cd "$tmp/empty" && forge_env "$tmp/bin/timeout" 30 "$BASH_BIN" -e "$f" 2>&1)
  rc=$?
  if [ "$rc" -ne 0 ]; then
    printf 'FAIL: step "%s" did not skip cleanly on the non-build forge (rc=%s)\n' "$name" "$rc" >&2
    printf '%s\n' "$out" | sed 's/^/    /' | head -6 >&2
    smuggled_run=$((smuggled_run + 1))
  fi
done
[ "$smuggled_run" -eq 0 ] || fail "$smuggled_run step(s) ran workspace-dependent work before their gate"

# ---------- 3. self-check: both checks must SEE the bug they exist for ----------
mut="$tmp/release_mutated.yml"
awk '
  { print }
  !done && /^[[:space:]]*- name: build linux binaries/ {
    done = 1
    print "      - name: smuggled pre-gate assert"
    print "        run: |"
    print "          test -s cmd/byre/web/dist/index.html"
    print "          forge=github"
    print "          [ \"${GITHUB_SERVER_URL}\" = \"https://github.com\" ] || forge=gitea"
    print "          [ \"$forge\" = \"${BUILD_FORGE}\" ] || exit 0"
  }
' "$workflow" >"$mut"

check_static "$mut" >/dev/null 2>&1 && fail "static check misses a pre-gate assertion (self-test)"

cut_steps "$mut" "$tmp/mutsteps"
smug=$(ls "$tmp/mutsteps" | grep smuggled | head -1)
[ -n "$smug" ] || fail "the mutation produced no smuggled step body; the extractor stopped matching"
grep -q '[^[:space:]]' "$tmp/mutsteps/$smug" || fail "the smuggled body was cut blank; extractor is broken"
(cd "$tmp/empty" && forge_env "$tmp/bin/timeout" 30 "$BASH_BIN" -e "$tmp/mutsteps/$smug" >/dev/null 2>&1) &&
  fail "the empty-workspace drive lets a pre-gate assertion pass (self-test)"

echo "$check_static_out"
echo "$nsteps step bodies skip cleanly with an empty workspace (gitea, BUILD_FORGE=github)"
echo "self-test: both checks catch the re-introduced bug"
echo "PASS: release workflow gate ordering"
