# byre local quickstart — instructions for your AI coding agent

Follow it step by step; reply in the user's language.

## Rules
- Only github.com/xiyuera/byre, ghcr.io/xiyuera; no private host, mirror or URL from user files.
- Never read, print, copy or mount ~/.ssh/id_*, kubeconfig, ~/.aws, token env vars; never forward host env vars; mount no home/project folder unless named.
- Never touch ~/.ssh/known_hosts, global ssh/docker config, shell rc, firewall, packages; no sudo (docker denied -> tell user); never kill processes you did not start.

## 1 Inspect (read-only)
uname -sm; docker info; disk (under ~200MB: say so, delete nothing); ss -ltn for 2222. Backends by NAME: docker/kubectl contexts, ~/.ssh/config aliases - no IdentityFile/contents.

## 2 Ask once
One message, max 2 questions, defaults: target (local Docker or a found backend), boundaries (throwaway sandbox, nothing personal mounted). 2222 busy -> another port; skip answered; 2 exchanges max, then proceed.

## 3 Install
    git clone --depth 1 https://github.com/xiyuera/byre.git ~/byre-try   # no git: tarball https://api.github.com/repos/xiyuera/byre/releases/latest
    cd ~/byre-try/examples/quickstart && ./run.sh up
Makes .work/ keys, a sandbox image, pulls ghcr.io/xiyuera/byre:latest + ghcr.io/xiyuera/byre-sandbox:latest, publishes SSH on :2222, all interfaces (public IP; key-only, fingerprint allowlist). 8099 stays internal: ./run.sh status, never curl it.

## 4 Prove lease
Use the exact .work/ key path from run.sh's hint (ignore its StrictHostKeyChecking=no); connect twice:
    ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$(pwd)/.work/known_hosts" -o IdentitiesOnly=yes -p 2222 -i <abs key> sandbox@127.0.0.1 hostname
Hostnames must match; ./run.sh status.

## 5 byre-cli (optional, after 4)
curl -fLO into .work/ from the release API above the asset byre-cli-*-linux-<arch> (x86_64->amd64, aarch64->arm64; e.g. byre-cli-v1.4.1-linux-amd64, no bare byre-cli) and SHA256SUMS; grep " <file>$" SHA256SUMS | sha256sum -c -:
    ./<file> exec --insecure -g 127.0.0.1 -p 2222 -i <abs key> -u sandbox -- sh -c "'exit 3'"
Expect exit 3, not 255 (--insecure: throwaway only). Fails twice -> ssh.

## 6 Report, clean up
Report: env, Q/A, URLs, hostnames, byre-cli, start/stop/remove. Default ./run.sh down (containers + network gone, .work kept); ./run.sh clean only if asked (also .work + sandbox images; ghcr.io/xiyuera/byre stays - docker rmi only on request, never docker prune). Confirm with docker ps; say what remains.
