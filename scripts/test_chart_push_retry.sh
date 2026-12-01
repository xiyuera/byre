#!/usr/bin/env bash
# Drive the chart-push retry loop from .github/workflows/release.yml with a stub `helm` and check the
# behaviour that the ghcr.io tag race forces:
#
#   1. a push that fails and then succeeds is retried, with the 15s / 30s backoff;
#   2. a push that reported an error but actually landed is NOT pushed again -- the race's usual
#      outcome is "the artifact is in the registry, only the tag request 404'd";
#   3. when every attempt fails, the step exits non-zero and prints the registry's error verbatim;
#   4. the attempt count is configurable, so a longer outage does not need a code change.
#
# The function under test is cut out of the workflow between its BEGIN/END markers instead of being
# copied here: a copy drifts, and a test of a copy proves nothing about what runs on a tag.
set -uo pipefail

repo_dir=$(cd "$(dirname "$0")/.." && pwd)
workflow="$repo_dir/.github/workflows/release.yml"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fn="$tmp/push_chart.sh"
awk '
  /^[[:space:]]*# BEGIN chart-push[[:space:]]*$/ { inside = 1; next }
  /^[[:space:]]*# END chart-push[[:space:]]*$/   { inside = 0; next }
  inside { print }
' "$workflow" >"$fn"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

# The workflow's copy, not ours, has to carry these. If someone rewrites the step and drops the
# markers, this is the failure that says so instead of a silent zero-case pass.
[ -s "$fn" ] || fail "no chart-push block in $workflow between the BEGIN/END markers"
grep -q 'push_chart()' "$fn" || fail "the chart-push block does not define push_chart()"
grep -q 'while :' "$fn" || fail "the chart-push block has no retry loop"
grep -q 'CHART_PUSH_MAX_ATTEMPTS' "$fn" || fail "the attempt count is not configurable"
grep -q 'helm show chart' "$fn" || fail "a retry does not check whether the version already landed"
grep -Eq '^[[:space:]]*push_chart "dist/byre-\$\{chart_ver\}\.tgz"' "$workflow" ||
  fail "release.yml never calls push_chart with the packaged chart"

stub="$tmp/bin"
mkdir -p "$stub"
cat >"$stub/helm" <<'STUB'
#!/bin/sh
# Behaviour comes from the environment; every call is logged so the test can count them.
printf 'helm %s\n' "$*" >>"$STUB_LOG"
case "$1" in
  push)
    n=$(grep -c '^helm push' "$STUB_LOG")
    result=$(printf '%s\n' "${STUB_PUSH_RESULTS:-fail}" | tr ' ' '\n' | sed -n "${n}p")
    [ -n "$result" ] || result=fail
    if [ "$result" = ok ]; then
      echo "Pushed: ghcr.io/xiyuera/charts/byre:0.8.6"
      exit 0
    fi
    printf '%s\n' "${STUB_PUSH_ERROR:-Error: failed to perform \"Tag\" on destination: sha256:681beed961ee: not found}" >&2
    exit 1
    ;;
  show)
    if [ "${STUB_SHOW_LANDED:-0}" = 1 ]; then
      echo "version: 0.8.6"
      exit 0
    fi
    echo 'Error: chart "byre" version "0.8.6" not found' >&2
    exit 2
    ;;
esac
echo "unexpected helm invocation: $*" >&2
exit 9
STUB
cat >"$stub/sleep" <<'STUB'
#!/bin/sh
# The backoff is part of what is being tested; the wait itself is not.
printf 'sleep %s\n' "$*" >>"$STUB_LOG"
exit 0
STUB
chmod +x "$stub/helm" "$stub/sleep"

failures=0
case_name=""
case_out=""
case_log=""

# run_case <name> <shell> [VAR=value ...] -- runs the extracted function once in a clean environment.
run_case() {
  case_name=$1
  case_shell=$2
  shift 2
  case_log="$tmp/$case_name.log"
  case_out="$tmp/$case_name.out"
  : >"$case_log"
  env PATH="$stub:$PATH" STUB_LOG="$case_log" "$@" \
    "$case_shell" -c \
    '. "$0"; push_chart "dist/byre-0.8.6.tgz" "oci://ghcr.io/xiyuera/charts" byre 0.8.6' "$fn" \
    >"$case_out" 2>&1
  case_rc=$?
  pushes=$(grep -c '^helm push' "$case_log")
  shows=$(grep -c '^helm show chart' "$case_log")
  sleeps=$(awk '/^sleep /{printf "%s%s", sep, $2; sep=","}' "$case_log")
  printf '\n### %s: rc=%s pushes=%s shows=%s sleeps=[%s]\n' \
    "$case_name" "$case_rc" "$pushes" "$shows" "$sleeps"
  sed 's/^/    /' "$case_out"
}

# check <label> <actual> <want>
check() {
  if [ "$2" != "$3" ]; then
    printf 'FAIL %s: %s is [%s], want [%s]\n' "$case_name" "$1" "$2" "$3" >&2
    failures=$((failures + 1))
  fi
}

# 1. plain success: one push, no retry, no sleep.
run_case first_attempt_ok bash STUB_PUSH_RESULTS=ok
check rc "$case_rc" 0
check pushes "$pushes" 1
check shows "$shows" 0
check sleeps "$sleeps" ""

# 2. fails once, second attempt succeeds: one landed-check, one 15s wait, two pushes.
run_case second_attempt_ok bash STUB_PUSH_RESULTS='fail ok' STUB_SHOW_LANDED=0
check rc "$case_rc" 0
check pushes "$pushes" 2
check shows "$shows" 1
check sleeps "$sleeps" "15"

# 3. the race itself: the push errors but the chart is in the registry -> do not push again.
run_case landed_despite_error bash STUB_PUSH_RESULTS='fail' STUB_SHOW_LANDED=1
check rc "$case_rc" 0
check pushes "$pushes" 1
check shows "$shows" 1
grep -q 'is in the registry after all' "$case_out" ||
  { printf 'FAIL %s: the landed case was not reported as such\n' "$case_name" >&2; failures=$((failures + 1)); }

# 4. every attempt fails: three pushes, two landed-checks, 15s then 30s, rc=1 and the registry's
#    own error in the log (the old step only said `failed to perform "Tag"`, with no attempt count).
run_case all_attempts_fail bash STUB_PUSH_RESULTS='fail fail fail' STUB_SHOW_LANDED=0
check rc "$case_rc" 1
check pushes "$pushes" 3
check shows "$shows" 2
check sleeps "$sleeps" "15,30"
grep -q 'failed to perform "Tag" on destination' "$case_out" ||
  { printf 'FAIL %s: the last registry error was not printed\n' "$case_name" >&2; failures=$((failures + 1)); }

# 5. the attempt count is a setting, not a literal: two attempts means two pushes and one wait.
run_case attempts_configured bash STUB_PUSH_RESULTS='fail fail fail' STUB_SHOW_LANDED=0 CHART_PUSH_MAX_ATTEMPTS=2
check rc "$case_rc" 1
check pushes "$pushes" 2
check shows "$shows" 1
check sleeps "$sleeps" "15"

# 6. the block must run under a POSIX shell as well: Gitea executes the same step (it exits early
#    at the forge gate, but the whole script still has to parse). Arrays or `[[ ]]` here would make
#    the release job red on Gitea before that `exit 0`.
if command -v dash >/dev/null 2>&1; then
  run_case posix_shell dash STUB_PUSH_RESULTS='fail ok' STUB_SHOW_LANDED=0
  check rc "$case_rc" 0
  check pushes "$pushes" 2
else
  printf '\n### posix_shell: skipped (no dash on this host)\n'
fi

printf '\n'
if [ "$failures" -ne 0 ]; then
  printf 'FAIL: %d assertion(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'ok: chart push retry loop behaves as specified (6 cases)\n'
