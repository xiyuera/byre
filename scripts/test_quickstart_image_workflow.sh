#!/usr/bin/env bash
# Drive the image-publish block of .github/workflows/quickstart-image.yml with a stub `docker` and
# check the behaviour a reader's first quickstart run depends on:
#
#   1. a tag build publishes that tag, and moves `latest` only when it is the highest tag -- a patch
#      cut after a higher minor must not move `latest` backwards for everyone pulling without one;
#   2. a manual run publishes `latest` from the commit it ran on;
#   3. the build context carries an EMPTY keys/id_key.pub. The image is keyless on purpose: the only
#      key allowed into a sandbox is the pool key, generated on the reader's machine, so an image that
#      baked one in would be publishing the other half of a private key to everybody;
#   4. an image that comes back with a non-empty authorized_keys fails the job, instead of the "it
#      built" line being the only evidence;
#   5. the Gitea-without-a-registry combination skips rather than failing a tag build that was fine.
#
# The block is cut out of the workflow between its BEGIN/END markers instead of being copied here: a
# copy drifts, and a test of a copy proves nothing about what runs on a tag.
set -uo pipefail

repo_dir=$(cd "$(dirname "$0")/.." && pwd)
workflow="$repo_dir/.github/workflows/quickstart-image.yml"
sandbox_dockerfile="examples/docker-sandbox/Dockerfile.sandbox"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

[ -f "$workflow" ] || fail "no $workflow"
[ -f "$repo_dir/$sandbox_dockerfile" ] ||
  fail "$sandbox_dockerfile is gone; the workflow copies it into the build context by that path"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

block="$tmp/publish.sh"
awk '
  /^[[:space:]]*# BEGIN publish-image[[:space:]]*$/ { inside = 1; next }
  /^[[:space:]]*# END publish-image[[:space:]]*$/   { inside = 0; next }
  inside { print }
' "$workflow" >"$block"

# The workflow's copy, not ours, has to carry these. If someone rewrites the step and drops the
# markers, this is the failure that says so instead of a silent zero-case pass.
[ -s "$block" ] || fail "no publish-image block in $workflow between the BEGIN/END markers"
grep -q 'docker buildx build' "$block" || fail "the publish-image block does not build an image"
grep -q "cp $sandbox_dockerfile" "$block" || fail "the block no longer builds $sandbox_dockerfile"
grep -q 'authorized_keys' "$block" || fail "the block no longer asserts anything about authorized_keys"
bash -n "$block" || fail "the publish-image block is not valid bash"

# A throwaway repository, so the tag decisions below are the ones asserted and not whatever tags
# happen to exist in the checkout this test runs in. Only the file the workflow copies has to be
# there, at the same relative path it uses in the real tree.
repo="$tmp/repo"
mkdir -p "$repo/$(dirname "$sandbox_dockerfile")"
cp "$repo_dir/$sandbox_dockerfile" "$repo/$sandbox_dockerfile"
(
  cd "$repo" || exit 1
  git init -q .
  git add -A
  git -c user.name=test -c user.email=test@example.invalid commit -qm base
  git tag v0.9.0
  git tag v1.0.0
) || fail "could not build the throwaway repository"

stub="$tmp/bin"
mkdir -p "$stub"
cat >"$stub/docker" <<'STUB'
#!/bin/sh
{
  printf 'docker'
  for a in "$@"; do printf ' [%s]' "$a"; done
  printf '\n'
} >>"${STUB_LOG:-/dev/null}"

cmd=${1:-}
case "$cmd" in
  login) exit 0 ;;
  buildx)
    case "${2:-}" in
      create) exit 0 ;;
      build)
        # Last argument is the build context: record what the context actually carries, because
        # "keyless" is the property this image must have and the Dockerfile cannot say it here.
        ctx=""
        for a in "$@"; do ctx=$a; done
        printf 'context: id_key.pub %s bytes\n' "$(stat -c %s "$ctx/keys/id_key.pub")" >>"${STUB_LOG:-/dev/null}"
        exit 0 ;;
      imagetools)
        case "$*" in
          *--format*)
            printf '"sha256:%s"\n' "$(printf '1%.0s' 1 2 3 4 5 6 7 8)" ;;
          *)
            printf 'Manifests:\n  Platform: linux/amd64\n  Platform: linux/arm64\n' ;;
        esac
        exit 0 ;;
    esac
    exit 0 ;;
  run)
    case "$*" in
      *authorized_keys*) printf '%s\n' "${STUB_KEY_BYTES:-0}"; exit 0 ;;
      *) printf '1\n'; exit 0 ;;
    esac ;;
  pull|info) exit 0 ;;
esac
exit 0
STUB
chmod +x "$stub/docker"

out=""
run_case() { # name ref refname keybytes want_rc
  name=$1 ref=$2 refname=$3 keybytes=$4 want_rc=$5
  log="$tmp/$name.log"
  env -i PATH="$stub:/usr/local/bin:/usr/bin:/bin" HOME="$tmp" \
    STUB_LOG="$log" STUB_KEY_BYTES="$keybytes" \
    GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0='*' \
    GITHUB_SERVER_URL=https://github.com GITHUB_REPOSITORY=xiyuera/byre \
    GITHUB_REF="$ref" GITHUB_REF_NAME="$refname" GITHUB_SHA="$(git -C "$repo" rev-parse HEAD)" \
    GH_TOKEN=stub REGISTRY= REGISTRY_USER=x REGISTRY_TOKEN=stub \
    BUILD_FORGE=github IMAGE_NAME=byre-sandbox \
    bash -c "cd '$repo' && bash '$block'" >"$tmp/$name.out" 2>&1
  rc=$?
  out="$tmp/$name.out"
  printf '\n== %s (rc=%d, want %d)\n' "$name" "$rc" "$want_rc"
  sed 's/^/   | /' "$out"
  [ "$rc" = "$want_rc" ] || fail "$name exited $rc, want $want_rc"
  [ -f "$log" ] || : >"$log"
}

want_tag()  { grep -Fq -- "$1" "$log" || fail "$2: docker was never asked for $1"; }
want_text() { grep -Fq -- "$1" "$out" || fail "$2: the block never said '$1'"; }
want_none() { if grep -Fq -- "$1" "$log"; then fail "$2: docker was asked for $1"; fi; }

run_case highest refs/tags/v1.0.0 v1.0.0 0 0
want_tag '[-t] [ghcr.io/xiyuera/byre-sandbox:v1.0.0]' "highest tag"
want_tag '[-t] [ghcr.io/xiyuera/byre-sandbox:latest]' "highest tag moves latest"
want_tag 'byre-sandbox:sha-' "highest tag records the commit"
want_tag 'context: id_key.pub 0 bytes' "highest tag: the build context must be keyless"
want_tag '[-t] [ghcr.io/xiyuera/byre-sandbox:v1.0.0]' "highest tag"
want_text "authorized_keys in ghcr.io/xiyuera/byre-sandbox:v1.0.0 is '0' bytes" "highest tag"

run_case older refs/tags/v0.9.0 v0.9.0 0 0
want_tag '[-t] [ghcr.io/xiyuera/byre-sandbox:v0.9.0]' "older tag"
want_none ':latest]' "older tag must not move latest"
want_text 'is not the highest tag' "older tag"

run_case manual refs/heads/main main 0 0
want_tag '[-t] [ghcr.io/xiyuera/byre-sandbox:latest]' "manual run publishes latest"
want_text 'publishing latest from' "manual run"

run_case baked-key refs/tags/v1.0.0 v1.0.0 83 1
want_text 'FAIL: the pushed image carries an authorized_keys file' "a baked key must fail the job"

# Same block, a forge with no registry wired up: skip, and above all exit 0 -- a tag build that was
# otherwise fine must not go red because this forge cannot publish.
log="$tmp/skip.log"; out="$tmp/skip.out"
env -i PATH="$stub:/usr/local/bin:/usr/bin:/bin" HOME="$tmp" \
  STUB_LOG="$log" GITHUB_SERVER_URL=https://git.example.invalid GITHUB_REPOSITORY=byre/byre \
  GITHUB_REF=refs/tags/v1.0.0 GITHUB_REF_NAME=v1.0.0 GH_TOKEN=stub \
  REGISTRY= REGISTRY_USER=x REGISTRY_TOKEN=stub BUILD_FORGE=gitea IMAGE_NAME=byre-sandbox \
  GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0='*' \
  bash -c "cd '$repo' && bash '$block'" >"$out" 2>&1
rc=$?
printf '\n== gitea without a registry (rc=%d, want 0)\n' "$rc"
sed 's/^/   | /' "$out"
[ "$rc" = 0 ] || fail "a forge without a registry must skip, not fail (rc=$rc)"
want_text 'skipping image publish for this forge' "gitea without a registry"
[ -f "$log" ] && fail "docker was called even though this forge cannot publish"

printf '\nquickstart-image workflow: all cases passed\n'
