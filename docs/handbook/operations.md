---
title: "Operations: deploy, rotate host keys, and read the metrics"
description: "Running byre: first install, the cluster permission that is not in the overlay, host-key rotation, metrics, flags, safe upgrades and uninstall."
---

# Operations

This is the runbook: it assumes you have read the README's Quick start and now want to run byre for real.
Field-level detail for each backend is in [backends.md](backends.md), and the failure-by-failure guide is
[troubleshooting.md](troubleshooting.md).

## Deploy

```sh
make image-push IMAGE_REGISTRY=<registry>/<team>   # builds, pushes, and records dist/images.txt
# fill the image reference in deploy/ (see below), then:
kubectl -n byre-system create secret generic byre-pool-key --from-file=id_key=/path/to/key
# On an upgrade, apply the CRD *first*, as its own step. Helm installs crds/ once and never updates
# them, so `helm upgrade` cannot carry a new status field; and a schema that lacks one does not fail
# loudly -- the API server prunes the write, the controller reads back zero, and recovery falls back
# to the instance's creation time. That is how 0.8.3 would have reaped live leases on first deploy.
kubectl apply -f deploy/crd/byreleases.yaml
kubectl apply -k deploy/
kubectl -n byre-system set image deploy/byre byre="$(sed -n 's/^IMAGE_REF=//p' dist/images.txt)"
make image-verify                                  # digest and registry must match the running pod
kubectl -n byre-system rollout status deploy/byre
```

The image reference in `deploy/deployment.yaml` is a **placeholder** (`<registry>/byre@sha256:<digest>`),
not a working default: this project has no registry of its own, and a bare name (`byre`) sends kubelet to
Docker Hub for `library/byre` — an ImagePullBackOff that reads like a broken manifest. Fill it in either
with an overlay whose `images:` block names the reference **exactly as written in the manifest**
(kustomize matches the string literally, because `sha256:<digest>` is not a digest it can parse), or with
`kubectl -n byre-system set image deploy/byre byre=<registry>/byre@sha256:<digest>`.

Pin by **digest**, not by tag. A tag is a mutable pointer: the same tag can be re-pushed with different
content, and with `imagePullPolicy: IfNotPresent` the node keeps its cached layers, so the Deployment
reports the new tag while the process is still the old build. A digest is a content hash — if the content
changes, the value changes, and a pull cannot silently answer with something else. `/healthz` prints the
version compiled into the binary, which is how you tell which build is actually running.

### The release page carries the digest to pin

Every tagged release publishes `images.txt` beside the binaries: `IMAGE_REF` is the reference a
Deployment should carry, `IMAGE_DIGEST` is what the registry answered for that tag when the release
was built. `scripts/record-release-image.sh` writes it by asking the registry (`HEAD
/v2/<image>/manifests/<tag>`), then fetching the manifest and hashing it, because a header is a claim
about a body and the two disagreeing means neither is safe to pin.

It is **not** covered by `SHA256SUMS`, deliberately: `SHA256SUMS` covers what a rebuild reproduces,
and `images.txt` records a registry's answer at one moment — a value no rebuild can reproduce. A
release whose tag was never pushed fails that step instead of publishing a guessed digest, so **push
the image for the tag before pushing the tag**. `PUSHED_AT` says `unknown` for the same reason: a
registry manifest carries no push timestamp, and an invented one would be the field everyone later
trusts.

Deploy from the release asset, not from whatever `dist/` holds on the machine doing the rollout:

```sh
curl -fsSLO <release-page-url>/images.txt        # the asset, not a local build's record
kubectl -n byre-system set image deploy/byre byre="$(sed -n 's/^IMAGE_REF=//p' images.txt)"
make image-verify IMAGES=images.txt              # digest AND registry prefix, against the running pod
```

`make image-verify` exits 2 when it cannot qualify the check — a bare digest with no registry to
compare against — because "could not check" must not read as "checked and fine". Comparing only the
digest is not enough: when the same blobs already exist under another registry name, containerd
downloads nothing, `imageID` keeps reporting the old repository, and the pod is not running what the
release page names.

**The pool key Secret is deliberately not part of `kubectl apply -k deploy/`** — creating it from a file
here would put a private key in git. Create it before the first rollout, in the same namespace:

```sh
kubectl -n byre-system create secret generic byre-pool-key --from-file=id_key=/path/to/pool_key
```

Skipping it does not fail loudly: the Deployment's volume on that Secret is not optional, so the Pod sits
in `CreateContainerConfigError` and never starts. That is the intended failure mode — the alternative
(making the volume optional) lets the gateway start with no key and fail every acquire with a misleading
SSH error instead.

`deploy/` creates: ServiceAccount, Role/RoleBinding (in the target namespace), Deployment (SSH front end
on 2222, health on 8099), Service (ClusterIP 2222). The configuration comes from a ConfigMap; the pool
key comes from the Secret above. Both are examples — copy, then edit.

## Image registries: two tiers

Two registries serve this cluster and they are not interchangeable. Below, `<your-gitea-host>:<port>`
is your Gitea instance's container registry endpoint — the one releases are published to — and
`<internal-registry-host>:<port>` is a throwaway registry that lives on the cluster network.

| registry | role | auth | what belongs there |
|---|---|---|---|
| `<your-gitea-host>:<port>` (Gitea container registry) | release source of truth | token — `write:package` to push, `read:package` to pull | anything a workload runs: versioned tags, digests, traceable to a repository |
| `<internal-registry-host>:<port>` (`registry:2`, self-signed CA) | scratch space | none — anonymous push is allowed | one-off experiments, manual builds, images nobody will need next month |

The rule is one line: **anything that reaches production comes from the Gitea registry**. An image in
the scratch registry is temporary by default and may be deleted without notice. The scratch registry
is kept rather than retired because it already speaks the v2 API, which is cheaper than teaching
everyone `docker save` / `ctr import` for the occasional hand-built image.

### Repository names differ

Gitea requires `owner/image` — two path segments, where `owner` is a user or an organisation, and the
image name is independent of any repository name. The migration therefore renamed single-segment
repositories:

| scratch registry | Gitea |
|---|---|
| `byre` | `byre/byre` |
| `gitea/runner:6.0.0` | `byre/runner:6.0.0` |
| `hermes-sandbox-desktop:ssh-uid10000-v19` | `byre/sandbox-desktop:ssh-uid10000-v19` |
| `library/ci-go:1.23` | `byre/ci-go:1.23` |
| `library/golang:1.23-alpine` | `byre/golang:1.23-alpine` |

Container packages are **not** linked to a repository (`repo_id = 0`): they appear under the
organisation's packages page (`/byre/-/packages/container/<image>`), and the repository's Packages tab
stays empty. Deleting a repository does not delete its images, and deleting an image is an
organisation-level action.

### Pulling from Gitea inside the cluster

Nothing on the nodes has to change. The registry presents a Let's Encrypt certificate for
`<your-domain>`, which every node already trusts (`openssl s_client -verify_return_error` returns 0 on
every node), so `registries.yaml` needs no CA entry for it — and therefore **no `systemctl restart k3s`**.
The existing entry for the scratch registry stays because that registry is self-signed.

This is deliberate: a credential inside `registries.yaml` is a credential on every node's disk. Pull
credentials belong in a `kubernetes.io/dockerconfigjson` Secret instead, which is what
`imagePullSecrets` is for:

```sh
kubectl -n <namespace> create secret docker-registry gitea-registry \
  --docker-server=<your-gitea-host>:<port> \
  --docker-username=<gitea user> \
  --docker-password=<token with read:package only>
```

Then reference it from the workload (`spec.imagePullSecrets`) or, for every pod in a namespace, from
the default ServiceAccount. Three namespaces need it: `byre-system`, `hermes` (CI runner, sandbox
templates) and `agent-sandbox-system`.

The pull token is a dedicated one: `read:package` and nothing else. A token that can push lets its
holder replace what production runs, and there is no reason for a node to hold one.

### Proving a pull actually went to Gitea

A `Successfully pulled image` event is not proof: when the same digest is already present locally — the
scratch registry and Gitea hold byte-identical blobs — containerd downloads nothing, and the node may
even report the old repository name in `imageID`. The honest check uses an image whose layers exist
**only** in Gitea:

```sh
kubectl -n hermes run pullprobe --image=<your-gitea-host>:<port>/byre/pullprobe:v1 \
  --overrides='{"spec":{"imagePullSecrets":[{"name":"gitea-registry"}],"nodeName":"<node>","restartPolicy":"Never"}}'
kubectl -n hermes get pod pullprobe -o jsonpath='{.status.containerStatuses[0].imageID}'
```

`byre/pullprobe:v1` is a 162-byte layer kept for exactly this purpose. The container has no shell, so a
pod that ends in `Failed` (exec `/bin/sh`) is expected; what matters is `imageID` naming
`<your-gitea-host>:<port>` after a non-zero download. Delete the pod when done.

## Build and publish the image

```sh
make image                                        # byre:<git describe>; lands in the local daemon only
make image-push IMAGE_REGISTRY=<registry>/<team>  # pushes <registry>/<team>/byre:<tag>; see the digest below
# then fill the placeholder in both places — they are matched as a string, see deploy/kustomization.yaml:
#   deploy/deployment.yaml:39          image: <registry>/byre@sha256:<digest>
#   deploy/kustomization.yaml images:  name: <registry>/byre@sha256:<digest>, newName: …, digest: …
```

`make image-push` pushes through `scripts/publish-image.sh`, which then writes the digest the registry
assigned into `dist/images.txt` — `IMAGE_REF` (the reference to pin), `IMAGE_TAG`, `IMAGE_DIGEST` and
`PUSHED_AT` — and appends `IMAGE_DIGEST=` to `dist/build-info.txt` when that release asset already
exists. A push that returns no digest exits non-zero instead of leaving a file that only looks complete.
`make image-verify` compares the running pod's `imageID` with that digest and exits non-zero on a
mismatch: that is the check that catches a re-pushed tag whose layers the node already had.

Two steps above are not optional and both fail in ways that do not mention them. `make image` only feeds
the local container runtime, and the manifest ships `<registry>/byre@sha256:<digest>` — a placeholder that
kubelet cannot resolve, so an unfilled `deploy/` stops in `ImagePullBackOff`. A missing `byre-pool-key`
Secret is worse: the volume is not `optional` (`deploy/deployment.yaml:77-80`), so the pod never starts
and sits in `CreateContainerConfigError`.

The image is a static binary on Alpine; nothing else is installed. The image's own user is `10001:10001`,
while the shipped Deployment runs the container as uid `65532` with `fsGroup: 10001`
(`deploy/deployment.yaml:23,27`). The `fsGroup` is what makes the `0400` Secret mount readable — the
ownership, not the uid, decides — and that pairing was verified on a real cluster in
`docs/acceptance/2026-11-17-deploy.md`. The two numbers should be the same; until the manifest is unified
on `10001`, describe the container by what the image says and by the `fsGroup` that makes it work.

### The host key

The gateway's **own** SSH host key lives on the `byre-hostkey` PVC (`host_key:
/var/lib/byre/hostkey/id_ed25519`). On first start the file does not exist and the gateway creates it,
logging the fingerprint (`generated a new host key and persisted it`). Distribute that fingerprint to
clients; from then on restarts keep the same identity.

To supply your own key instead, mount a Secret at that path — an existing file is never rewritten.

Rotation (deliberate):

```sh
kubectl -n byre-system scale deploy/byre --replicas=0
kubectl -n byre-system exec <debug-pod> -- rm /var/lib/byre/hostkey/id_ed25519   # or replace the file
kubectl -n byre-system scale deploy/byre --replicas=1
kubectl -n byre-system logs deploy/byre | grep fingerprint                       # publish the new one
# on every client:
ssh-keygen -R '[<gateway-host>]:<port>'
```

#### Rotation without client cutover (host certificate)

A host certificate moves what clients pin from the key to a CA: the gateway presents a certificate
signed by that CA, and any key the CA signs is accepted. Rotation then needs no client-side change
(ADR-0019).

```sh
# once, on a trusted machine; keep host_ca private — it is the trust anchor from now on
ssh-keygen -t ed25519 -f host_ca -N '' -C byre-host-ca
# sign the gateway's host key public half (id_ed25519.pub beside host_key)
ssh-keygen -s host_ca -I byre-gateway -h -n <gateway-host> -V +52w id_ed25519.pub
# writes id_ed25519-cert.pub; mount it beside the key and point host_key_cert at it
```

The order is the dual-trust window, and it is not optional:

1. While the gateway still presents the plain key, every client adds one line to known_hosts:
   `@cert-authority [<gateway-host>]:<port> ssh-ed25519 AAAA...` — the contents of `host_ca.pub`.
   The existing plain entry keeps working; the CA line does nothing until a certificate is presented.
2. Set `host_key_cert: /var/lib/byre/hostkey/id_ed25519-cert.pub` and restart the gateway. It now
   presents only the certificate. A plain known_hosts entry does not accept a presented certificate,
   so a client that skipped step 1 must add the CA line before it can connect again.
3. Later rotation: generate a new host key, sign it with the same CA, replace the key and certificate
   files, restart. No client changes.

`host_key_cert` requires `host_key`, and the certificate must certify exactly that key; a mismatch
fails `-check-config` and startup. The certificate's validity (`-V`) is yours to renew: re-sign with
the same CA before it expires — the same zero-touch step as a rotation.

If the build host cannot reach a base-image registry, build the binary first and use the prebuilt
variant, which pulls nothing (`FROM scratch`):

```sh
CGO_ENABLED=0 GOOS=linux go build -trimpath -o bin/byre ./cmd/byre
podman build -f Dockerfile.prebuilt -t <registry>/byre:<tag> .   # docker works the same way
```

Pin the image by **digest**, not by tag: with `imagePullPolicy: IfNotPresent` a re-pushed tag keeps the
node's cached layers, so the Deployment reports the new tag while the running process is still the old
build (`/healthz` shows the truth — it prints the version stamped into the binary).

```sh
podman push --digestfile /tmp/digest <registry>/byre:<tag>
kubectl -n byre-system set image deploy/byre byre=<registry>/byre@<digest>
```

### The grant that is not in the overlay

`kubectl apply -k deploy/` installs the gateway **in its own namespace**. Creating and deleting the
instances it leases happens in a *different* namespace, and kustomize's `namespace:` rewrites every
object at once, so that grant is a separate apply (`deploy/instances-rbac.example.yaml`).

The example file carries two namespace placeholders; fill them in and apply it on its own:

```sh
INSTANCES_NS=<instances-ns> GATEWAY_NS=byre-system \
  sed -e "s/__INSTANCES_NS__/$INSTANCES_NS/g" -e "s/__GATEWAY_NS__/$GATEWAY_NS/g" \
  deploy/instances-rbac.example.yaml | kubectl apply -f -
```

The instance namespace must equal `backends[].namespace`, and the gateway namespace must equal the
kustomization's `namespace:`.

Skipping it produces the most misleading failure this project has: `/healthz` is green, the pool never
warms, and every checkout returns 403 — which reads as "the backend is down". Check it first when the
gateway is alive but cannot hand out instances:

```sh
kubectl -n <instances-ns> auth can-i patch <plural-resource> --as system:serviceaccount:<gateway-ns>:byre
```

`<plural-resource>` is the `resource` from the backend's `provider` block, and the API group is whatever
that block names — the gateway hardcodes neither. The deployment this project was written on uses
`sandboxclaims` from `extensions.agents.x-k8s.io`; that is one claim API among many, not a requirement.

**If `pool_size > 0`,** the gateway will start creating instances immediately. Set `pool_size: 0` in the
ConfigMap for a first smoke test if you do not want warm capacity yet; the value is explicit now (a
literal 0 is no longer rewritten to the default of 2), so `/readyz` is green by construction in that mode.
An explicit `grace: 0s` is kept as written too: a zero reconnect window is accepted, it just means a
disconnect ends the lease share. And the setting only applies to drivers that implement `Create` —
`endpoints` and `command` never warm anything.

The ConfigMap generated by kustomize carries a content hash in its name (`byre-config-<hash>`). Do not
write `kubectl get cm byre-config` into a runbook — it 404s. Read the name from the Deployment:

```sh
kubectl -n byre-system get deploy byre -o jsonpath='{.spec.template.spec.volumes[?(@.name=="config")].configMap.name}'
```

## Validate a configuration before shipping it

```sh
byre -config /etc/byre/config.yaml -check-config
```

Exits non-zero and lists *every* violation (not the first one) when the file is wrong: unknown fields,
an unknown or missing `provision` value, fields that this provision requires but the file omits,
duplicate fingerprints, malformed endpoints, missing required values, an explicit zero where zero cannot
work (`ttl`, `ssh.port`, `ready_timeout`), and a fingerprint that decodes to something other than 32 bytes.

It checks the configuration, not the cluster: under `-check-config` the Kubernetes drivers are
validated and built without API clients, so this runs on a workstation with no credentials. Whether
the cluster would accept the objects is a separate question — that one is answered by the
`auth can-i` check above and by the first acquire.

It also cannot see intent. `deploy/config.example.yaml` passes with `rc=0` while every value is still a
`<placeholder>` and the fingerprint is 32 zero bytes: the validator checks shapes (base64, `host:port`, a
known `provision`), not whether you meant to edit the file.

It also probes `host_key`: an existing path must be a file, and a missing one must be creatable in its
nearest existing ancestor, because a first start that cannot write the generated key dies halfway.
`host_key` itself is **required**: without it every restart changes the fingerprint clients pin, and every
client with strict host-key checking stops connecting. `-allow-ephemeral-hostkey` exists for tests and lab
runs only; it is a command-line flag, never a config key, so a deployment cannot opt out by editing its own
ConfigMap. Even with the flag, the omission is printed as a warning.

## Health

The `:8099` listener serves the endpoints below (see [Lease status API](#lease-status-api) and [Management API](#management-api)):

| endpoint | question | used by |
|---|---|---|
| `GET :8099/healthz` | is the process alive? prints `ok <version>` from the binary | livenessProbe |
| `GET :8099/readyz` | can this process provision instances? | readinessProbe |
| `GET :8099/metrics` | Prometheus text | scraping |
| `GET :8099/status` | JSON lease and instance snapshot, read-only | operators, observers, `byre status`, web console |
| `GET :8099/ui/` | React web console (English/Chinese, three views, read-only by default); `/ui` redirects `301` here | humans in a browser |
| `GET :8099/api/v1/capabilities` | public read-only `{"admin_enabled":true|false}` | web console, scripts |
| `POST :8099/drain` | legacy drain alias: starts the same drain, returns `202` JSON; **requires `Authorization: Bearer`** (503 `admin_disabled` when unset, 401 otherwise) | operators draining a pod before a rollout |
| `/api/v1/admin/*` | Bearer-protected management endpoints (`renew`, `release`, `rebuild`, `pool-target`, `drain`, `capabilities`, `operations/{id}`); writes also need `Idempotency-Key` | web console management mode, admin scripts |

`/readyz` is 200 when there is no pool, or at least one instance is warm, or the last fill created one; it
is 503 otherwise and its body names the pool target, the warm count and the last error (ADR-0011). It is
also 503 while draining (`not ready: draining`). The
bundled manifest uses `/healthz` for liveness and `/readyz` for readiness — a rollout that cannot
provision stays red instead of going green behind a broken pool. What `/readyz` still does *not* say: the
instances it hands out may be broken in ways only a real session reveals (see
[the grant that is not in the overlay](#the-grant-that-is-not-in-the-overlay) and ADR-0005).

The port is compiled in: `&http.Server{Addr: ":8099"}` in `cmd/byre/main.go:147`, with no config key and
no flag. Two consequences: a second gateway on the same host cannot start — it binds its SSH listener,
logs `health endpoint failed: listen tcp :8099: bind: address already in use` and shuts down. Two processes
that share a host network namespace cannot both bind `:8099`; Kubernetes pods each have their own network
namespace, so multiple gateway replicas do not collide on this port.

The complete metric list:

| metric | type | meaning |
|---|---|---|
| `byre_up` | gauge | always 1 while the process serves |
| `byre_build_info{version,commit,build_date}` | gauge | what is actually running (`/healthz` prints the same stamp) |
| `byre_leases_active` | gauge | leases with at least one open connection |
| `byre_leases_idle` | gauge | leases without connections, waiting for the reaper |
| `byre_leases_adopted` | counter | leases recovered from existing instances at startup |
| `byre_leases_adopted_pending` | gauge | adopted leases no connection has picked up yet |
| `byre_oldest_idle_lease_age_seconds` | gauge | oldest idle lease; growing past `ttl+grace` means the reaper is stuck |
| `byre_store_rows_unmanaged` | gauge | lease-store rows with no lease in this process's memory (foreign, retired, or stale rows); refreshed by the allocating leader |
| `byre_pool_target{backend}` | gauge | warm capacity this backend is trying to hold (0 = no pool) |
| `byre_pool_warm{backend}` | gauge | warm instances per backend; 0 for drivers without a pool (`endpoints`, `command`) |
| `byre_pool_inflight{backend}` | gauge | creations in progress |
| `byre_pool_fill_seconds` | histogram | duration of one fill, including the failures inside it |
| `byre_pool_fill_errors_total` | counter | failed instance creations during a fill |
| `byre_handshake_fail_total` | counter | readiness probes where the port answered but SSH did not |
| `byre_release_errors_total` | counter | failed release attempts (one release may count up to three) |
| `byre_acquire_total{backend,result}` | counter | acquisitions by outcome: `reuse`, `pool`, `created`, `error` |
| `byre_process_resident_memory_bytes` | gauge | RSS from `/proc`; the number the memory limit is judged by |
| `byre_draining` | gauge | 1 after `POST /drain` until the process exits, 0 otherwise |
| `byre_ssh_live_conns` | gauge | open client TCP connections tracked by the SSH front end; a drained pod exits once this reaches 0 or `-drain-timeout` elapses |

Alerting: use `byre_pool_warm < byre_pool_target` **and only when `byre_pool_target > 0`** — a static
backend has no pool and a naive comparison fires forever.

## Lease status API {#lease-status-api}

`GET :8099/status` returns one JSON document describing the leases byre knows about and the
instances and warm pools of each configured backend. Unlike `/metrics`, it is built through the
`backend.Backend` abstraction and the lease table, not from Prometheus gauges or Kubernetes labels,
so it works for `claims`, `workloads`, `endpoints` and `command` backends alike.

- **Port and listener**: the gateway's existing `:8099` port (the same listener as `/healthz`,
  `/readyz` and `/metrics`). No config key or flag is needed. The shipped `Service/byre` also
  exposes port `8099` inside the cluster.
- **Read-only**: only `GET` is accepted. `POST`, `PUT`, `PATCH` and `DELETE` return `405 Method Not
  Allowed` (`Allow: GET`). The endpoint cannot acquire or release instances and does not touch lease
  `ttl`, `grace`, reference counts, `LastSeen` or the reaper.
- **No auth of its own**: authentication is none beyond what protects the network path to port
  `8099`, the same boundary as `/metrics`. Keep `:8099` on the pod network and ClusterIP Service;
  do not publish it on a public LoadBalancer or Ingress without network controls.

```sh
curl -s http://<pod-ip-or-service>:8099/status
```

Where the lease rows come from depends on `lease.store`:

- `memory` (the default, `lease.store` unset): the replica's in-memory lease table. A follower
  replica's own table only holds leases created on that replica; instance counts still come from
  each backend.
- `crd` (`lease.store: crd`): the `ByreLease` bindings returned by the lease store merged with this
  replica's in-memory table. This means a follower replica also reports leases instead of an empty
  view. Live in-memory rows win for `refs`, `state` and `phase`; whichever source has the later
  `last_seen` wins for the idle clock. Every row's `address` is refreshed from the backend's `List`
  when that backend returns an address for the instance.

If the lease store cannot be listed, the handler still answers `200` with whatever the in-memory
table holds (possibly `leases: []`) and sets the top-level `store_error` string. If a backend's
`List` fails, that backend's summary entry carries `error` and omits `instances`; the lease rows are
still returned.

```json
{
  "collected_at": "2026-12-26T01:20:00Z",
  "lease_count": 1,
  "leases": [
    {
      "identity": "eng:WcHWo47zy7eN",
      "name": "eng",
      "fingerprint_prefix": "WcHWo47zy7eN",
      "backend": "sandbox",
      "instance": "byre-0332de39",
      "instance_uid": "9b3...",
      "address": "sandbox-cthkq.hermes.svc:22",
      "state": "leased",
      "phase": "Leased",
      "last_seen": "2026-12-25T17:15:33Z",
      "idle_seconds": 65,
      "expired": false,
      "refs": 0,
      "revision": "3f2a..."
    }
  ],
  "backends": [
    {"name": "sandbox", "instances": 8, "warm_pool": 0, "pool_target": 0, "pool_inflight": 1}
  ],
  "ttl_seconds": 1800,
  "grace_seconds": 60,
  "draining": false,
  "role": "leader"
}
```

| Field | Meaning |
|---|---|
| `identity` | Display label `<name>:<fingerprint_prefix>` when `name` is set, otherwise the prefix alone |
| `name` | Stable identity name from the config `identities` block (omitted when unset) |
| `fingerprint_prefix` | First 12 characters of the bare base64 SHA256 fingerprint — **never the full fingerprint or public key** |
| `backend` | Configured backend name (e.g. `sandbox`), matching `lease.backend` |
| `instance` | Backend instance identifier (claim name for `claims`, endpoint `host:port` or driver ID otherwise) |
| `instance_uid` | Kubernetes object UID when known (omitted otherwise) |
| `address` | Current SSH address reported by the backend (`List` preferred over the lease record) |
| `state` | Lifecycle state of the lease: `leased`, `pending` or `draining` (`leased`/`draining` from store phase) |
| `phase` | ByreLease phase spelling: `Leased`, `Pending` or `Draining` |
| `last_seen` | Last activity time in UTC RFC3339; omitted when unknown (idle_seconds stays 0 and expired false) |
| `idle_seconds` | Seconds since `last_seen` (rounded to 0.1s, clamped at 0); 0 when `last_seen` is unknown |
| `expired` | `refs == 0` and `idle` is at or beyond the reaper horizon `ttl + grace` (store-only rows on a replica report `refs: 0`); the query itself never reaps or modifies TTL |
| `refs` | Open connections tracked by this replica (0 on followers for store-only rows) |
| `revision` | Opaque per-lease revision token; management writes must send it back as `expected_revision` so stale writes fail with `409` |
| `ttl_seconds` | Configured lease `ttl` in seconds (also shown by `byre status` and `/ui/`); stale/expired rows are judged against `ttl + grace` |
| `grace_seconds` | Configured `lease.grace` in seconds; the reaper horizon is `ttl_seconds + grace_seconds` |
| `draining` | Whether this replica is currently draining |
| `role` | This replica's role: `leader`, `follower`, or `standalone` when leader election is not enabled |
| `backends[].name` | Configured backend name |
| `backends[].instances` | Number of instances the backend's `List` returned (`endpoints`: total configured endpoints); omitted only when `List` returns an error. Drivers that cannot list and return an empty result (such as `command` without `command.list`) report `0` with no `error` field |
| `backends[].warm_pool` | Warm instances currently in byre's pool (0 for backends without a pool, such as `endpoints` and `command`) |
| `backends[].pool_target` | Configured pool size (`pool_size`), 0 when no pool is configured |
| `backends[].pool_inflight` | Instance creations currently in flight for this backend's pool |
| `backends[].error` / `store_error` | Present only when listing that backend or the lease store failed |

`/metrics` and its follower semantics are unchanged: a follower still exports its own process-local
`byre_leases_*` gauges (which read 0 there). Use `GET /status` — or query both replicas and combine by
`identity` — when you want the lease view rather than per-process counters.

### Human views: `byre status` and the web console {#human-status-views}

The `byre` binary also has a read-only CLI subcommand. It takes no Kubernetes credentials and reads only
`GET /status`.

`byre status` (alias `byre ls`) prints an aligned table with `IDENTITY`, `BACKEND`, `INSTANCE`,
`PHASE`, `IDLE`, `TTL` and `LAST_SEEN` columns. Rows past the reaper horizon are marked `(stale)` in
`PHASE`. `--json` prints the exact JSON document `GET /status` returns. `--timeout` sets the HTTP timeout
(default `10s`).

```sh
# Inside the gateway container it defaults to http://127.0.0.1:8099:
kubectl exec -n byre-system deploy/byre -- byre status
kubectl exec -n byre-system deploy/byre -- byre status --json

# From your workstation via port-forward:
kubectl port-forward -n byre-system svc/byre 8099:8099
byre status                          # or: byre status --url http://127.0.0.1:8099
BYRE_URL=http://127.0.0.1:8099 byre ls --json
```

`--url` accepts either the base URL (`http://host:8099`) or the full endpoint URL
(`http://host:8099/status`), and `BYRE_URL` sets the default. Exit status is `0` on success, `1` when the
endpoint cannot be reached or returns non-200 / non-JSON data, and `2` for bad usage.

#### Web console (`/ui/`) {#web-console}

`GET :8099/ui/` serves the React 19 web console embedded from `cmd/byre/web/dist` (hashed static assets
and favicon served under `/ui/`; `script-src 'self'`, no external fonts or CDN). `/ui` redirects `301`
to `/ui/`. The console ships in **v1.4.0** and later (and source builds); it is not in the v1.3.0 image.

```sh
kubectl port-forward -n byre-system svc/byre 8099:8099
# Open http://localhost:8099/ui/
```

- **Three hash-routed views:** Overview (`/ui/#/overview`), Leases (`/ui/#/leases`) and Backends
  (`/ui/#/backends`). The UI follows the browser language (English/Chinese) by default; the header
  selector switches it and stores the choice in `localStorage`. It is a light-themed interface.
- **Triage-oriented read view:** summary cards, a risk-ordered attention list for reclaim and failure
  states, and backend capacity with a `Fixed host pool` / `固定主机池` label for static `endpoints`
  pools (with a note that fixed pools do not count instances). Data auto-refreshes every 10 seconds,
  pausing when the user pauses it or the browser tab is hidden. Failed refreshes keep the last loaded
  snapshot and surface an error.
- **Lease detail drawer and deep links:** selecting a lease opens a drawer and sets
  `/ui/#/leases?selected=<identity>`; opening that URL directly opens the same lease (if the lease
  disappears, the parameter is cleared).
- **Read-only by default:** without management mode it issues no mutating requests. There is no byre
  self-upgrade button and no template-edit button. Like `/status` and `/metrics`, port `8099` has no
  read-side authentication, so reach `/ui/` over ClusterIP, the pod network or `kubectl port-forward`.

<img src="/assets/web-console-overview.en.png" alt="byre web console overview">

<img src="/assets/web-console-lease-details.en.png" width="360" alt="Lease details drawer">

### Management mode in the console

When `BYRE_ADMIN_TOKEN` is configured on the server (`admin_enabled: true`), clicking **Enable management
mode** prompts for the token and stores it in `sessionStorage` for the current browser tab (exiting
management mode removes it and clears cached admin capabilities). Management calls send
`Authorization: Bearer <token>`. The actions shown depend on `GET /api/v1/admin/capabilities`:

| Console action | API | Availability and confirmation |
|---|---|---|
| Reset idle timer | `POST /api/v1/admin/leases/renew` | Sends fresh `expected_revision`; updates `last_seen` |
| Release lease | `POST /api/v1/admin/leases/release` | Requires typing the full `identity`; closes active connections and releases the instance |
| Rebuild instance | `POST /api/v1/admin/leases/rebuild` | Shown only when the backend's `can_rebuild` is true (not for `endpoints`); requires full `identity` |
| Drain replica | `POST /api/v1/admin/drain` | Requires typing `DRAIN`; starts the graceful drain described in [Restarting or upgrading safely](#restarting-or-upgrading-safely) |
| Adjust warm pool target | `POST /api/v1/admin/backends/pool-target` | Shown for backends with `can_edit_pool`; uses fresh `expected_target` |

The console refreshes `/status` with `cache: no-store` before any write to obtain the current `revision`
or `pool_target`, and sends `Idempotency-Key` (16–128 characters) on every management write. Lease writes
carry `expected_revision` and destructive lease writes carry `confirmation: <full identity>`. Release,
rebuild and pool-target changes return `202` with an operation object; the UI polls
`GET /api/v1/admin/operations/{operation_id}` until it reaches a terminal state. On `409`
(`lease_changed` or `pool_target_changed`), on backend failure, or when the network drops mid-write or
mid-poll so the outcome is unknown, it refetches `/status` and shows an unconfirmed-result banner rather
than automatically replaying the POST. A `409` revision conflict includes `details.current_revision`.

## Management authentication and API {#management-api}

Management authentication is controlled by one environment variable on `byred`, `BYRE_ADMIN_TOKEN`:

- It must be valid UTF-8 of **at least 32 bytes**; an invalid non-empty value makes `byred` log
  `invalid admin token configuration` and exit with code 2 at startup.
- When unset, management is disabled and **strictly read-only**: every `/api/v1/admin/*` request and
  `POST /drain` returns `503` with error code `admin_disabled`.
- Once set, anonymous or wrong-token calls to those endpoints return `401` (`unauthorized`,
  `WWW-Authenticate: Bearer`). A valid token is required as `Authorization: Bearer <token>`.
- Protected write endpoints also require `Idempotency-Key` of 16–128 visible characters (reusing a key
  with a different body returns `409 idempotency_conflict` once that key's request is in flight or
  succeeded and cached) and `Content-Type: application/json`. Failed requests release the key, so
  after a `409 lease_changed` update `expected_revision` from `details.current_revision` and retry
  with the same key. Only successful responses are cached and replayed; the cache lives in one
  process (256 entries, 1-hour TTL) and is lost on restart or leader failover, so `expected_revision`
  — not the cache — prevents stale writes across replicas.
  `GET /api/v1/admin/capabilities` and `GET /api/v1/admin/operations/{id}` need only the Bearer header.
  For the legacy `POST /drain`, `Idempotency-Key` is optional on an empty-body call; every
  `/api/v1/admin/*` write call requires it.
- When a browser sends an `Origin` header on a write, it must match the request `Host` (`403` otherwise);
  plain CLI `curl` calls without `Origin` are accepted. Requests hitting a follower are forwarded to the
  current leader's internal address, so write execution happens on the leader.

To configure the token on Kubernetes, create a Secret and mount or inject it as `BYRE_ADMIN_TOKEN`:

```sh
kubectl -n byre-system create secret generic byre-admin --from-literal=token="$(openssl rand -hex 32)"
```

`deploy/admin-secret.example.yaml` in the repository shows the matching Secret manifest (key `token`).
With Helm, leave `admin.existingSecret` empty for read-only operation, or set it to a pre-created Secret
name and `admin.secretKey` (default `token`) in `charts/byre/values.yaml` so the chart injects
`BYRE_ADMIN_TOKEN` without putting the token itself into values or ConfigMaps.

The endpoints on `:8099`:

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /api/v1/capabilities` | none (public, read-only) | Returns `{"admin_enabled":true|false}` |
| `GET /api/v1/admin/capabilities` | Bearer | `role` plus per-backend `release_behavior`, `can_rebuild`, `can_edit_pool`, `pool_target` |
| `POST /api/v1/admin/leases/renew` | Bearer + `Idempotency-Key` | JSON `{"identity","expected_revision"}`; synchronous `200` with new `revision` and `last_seen` |
| `POST /api/v1/admin/leases/release` | Bearer + `Idempotency-Key` | JSON `{"identity","expected_revision","confirmation","force"}` where `confirmation` equals `identity`; `202` operation |
| `POST /api/v1/admin/leases/rebuild` | Bearer + `Idempotency-Key` | Same body; rejects static `endpoints` backends (`unsupported`); `202` operation |
| `POST /api/v1/admin/backends/pool-target` | Bearer + `Idempotency-Key` | JSON `{"backend","target","expected_target","confirmation":true}`; `202` operation |
| `POST /api/v1/admin/drain` | Bearer + `Idempotency-Key` | JSON `{"confirmation":"DRAIN"}`; `202` `{"status":"draining","request_id":"..."}` |
| `GET /api/v1/admin/operations/{operation_id}` | Bearer | Polls an async operation: `status` (`queued`/`running`/`succeeded`/`failed`), `result` or `error` |

Public read-only principle: `/healthz`, `/readyz`, `/metrics`, `/status`, `/ui/` and
`/api/v1/capabilities` carry no credential. Keep `:8099` on the pod network and the ClusterIP Service;
do not expose it through a public LoadBalancer or Ingress without network policy and access controls.
The Bearer token protects mutations, not read access, and operators must still restrict who can reach
the management listener on untrusted networks.

## Turning on the lease store## Turning on the lease store

By default the lease table lives in memory: a restart empties it, and every identity cold-starts while the
instance it was using is still running. Setting `lease.store: crd` moves the table into `ByreLease` objects,
so a restart — or a second replica — reads the same truth (ADR-0013).

**Preconditions, both checkable before touching any config:**

```sh
kubectl get crd byreleases.byre.io
kubectl auth can-i list byreleases.byre.io -n <namespace> \
  --as=system:serviceaccount:<namespace>:byre
```

If the CRD is missing, apply `deploy/` (it includes `crd/byreleases.yaml`). The second command answers "can
the *pod's* identity do this", which is the one that matters — an admin kubeconfig proves nothing here.

**The change** is two lines in the backend configuration:

```yaml
lease:
  store: crd
  namespace: <the namespace the instances live in>
```

`lease.kubeconfig` is only needed when no backend already has a cluster client. When one does, its client is
reused on purpose: two clients could point at two different clusters.

**Verify in this order.** Each step fails differently, and skipping to the last one hides which:

1. **Startup.** The log line reads `lease store kind=crd namespace=…`. If it instead reads
   `could not read the lease table at startup`, the pod's identity lacks the RBAC above — and by design the
   gateway still starts, degrading to annotation recovery rather than refusing every session.
2. **One connection.** `kubectl get byreleases -n <ns>` shows one object per live lease, carrying
   `spec.identity`, `spec.instance`, and `spec.name` when `identities[].name` is configured. An empty
   `spec.name` with names configured means the fingerprint spelling does not match — see the note in the
   store's `identityNames`.
3. **Restart.** The startup log reports `adopted: N` for N live leases, and a reconnect from the same
   identity returns the **same** `spec.instance`. This is the whole point; before ADR-0013 this step
   cold-started everyone. A lease that only its annotation knew about gets its `ByreLease` written at
   this moment, so `kubectl get byreleases` shows one row per adopted lease immediately; if that write
   fails, `byre_leases_unpersisted` says so and the sweep retries it (ADR-0015).
4. **Delete an instance object.** Within seconds `kubectl get byreleases` loses that row and the next
   connection gets a fresh instance, without a restart. This exercises the watch (part 4).

**Rollback** is removing `lease.store` and restarting: the table returns to memory and the CRs are then
ignored. Leave them in place — they are the only record of which instance each identity was using at the
moment of rollback, and re-enabling the store picks them up again.

**What to watch afterwards:**

- `byre_leases_unpersisted` above zero means the table and the store disagree. It heals on the next
  successful write (the sweep retries), so a spike is an apiserver blip; a flat non-zero is a permissions or
  CRD problem, and the error log names it.
- `byre_persist_errors_total` climbing without recoveries means writes are failing outright.
- An instance in `lease fail` counts separately from one that is merely unreachable.

## Reclaiming a retired identity {#retired-identities}

An identity removed from `identities` is deliberately left alone by adoption and by the TTL reaper: in
a namespace shared with another byre deployment, an identity that is absent here may be live there.
Because neither path tracks it, its `ByreLease` row and its instance can outlive the removal by weeks.
Use `lease.retired_identities` to tell this deployment which removed identities were *ours* and may be
reclaimed. Never put another deployment's fingerprint on this list: entries are fingerprints only.

```yaml
lease:
  store: crd
  namespace: hermes
  retired_identities:
    - "t4bRm4xMhs9CLDWS6IMdimYskWm1ONKo0svRcRSNOwo" # fingerprint, with or without SHA256:
  retired_grace: 10m                                # default 10m; 0s reclaims on the first sweep
```

Each entry is a fingerprint (`spec.identity`, with or without `SHA256:` and base64 padding). Identity
names (`spec.name`) are not accepted and configuration validation rejects them: `spec.name` is the
label the deployment that wrote a row chose, and a neighbour sharing the namespace may have used the
same name for a different key, so a name match could reclaim a neighbour's row and release its
instance. Validation also refuses an entry that matches an active identity's fingerprint or is
duplicated. Retired entries never enter the adopted table and never go through the TTL reaper, so
`lease.ttl` and `lease.grace` keep their meaning.

On startup `Recover` and on every leader reap sweep (every 30s), the manager lists the lease store and
records the first time it sees each retired binding. Once that binding has been continuously visible to
the current leader for `retired_grace`, it calls the backend's `Release` for `spec.instance` first (for
claims that deletes the `SandboxClaim`, and an already-missing claim counts as released) and only then
deletes the `ByreLease` row. If the release fails or the binding's backend is no longer configured, the
CR stays as the record of the leaked instance and the next sweep retries. Rows for identities currently
in the in-memory lease table are never touched, and a retired row whose `spec.instance` is held right
now by a live in-memory lease is skipped until that lease is gone. The grace clock lives in memory, so
a leader restart or failover starts the grace window afresh rather than deleting anything early.

`byre_store_rows_unmanaged` is the gauge for reconciling the store against memory: it counts rows in the
lease store that have no entry in this process's lease table. It is refreshed by the allocating leader at
`Recover` and on each reap sweep (0 when no store is configured; followers that have never led report 0).
Foreign rows and retired rows still inside their grace period also count as unmanaged, so after a reclaim
the gauge drops by the number of retired rows removed while a neighbour's rows keep it non-zero. A row
that persists while its instance is already gone is often a stale row for an unlisted removed identity.

Never clean up a leftover lease by deleting only its `ByreLease` object: the CR is a pointer, and deleting
it neither deletes the `SandboxClaim` nor stops the pod. For a one-off manual cleanup, delete the claim
first, wait until its pod is gone, and only then delete the CR:

```sh
kubectl -n hermes delete sandboxclaim <claim-name> --wait=false
kubectl -n hermes get pods -l byre.io/identity=<fingerprint>   # until empty
kubectl -n hermes delete byrelease <byrelease-name>
```

## Tunables {#tunables}

| key | default | guidance |
|---|---|---|
| `lease.ttl` | `600s` | must exceed the client's idle timeout (reference client: 300s) |
| `lease.grace` | `60s` | reconnect window after a disconnect; absorbs `ControlPersist` expiry |
| `lease.retired_identities` | `[]` | fingerprints of this deployment's removed identities whose leftover CRs and instances may be reclaimed; names are not accepted |
| `lease.retired_grace` | `10m` | observation window before a listed retired binding is released; measured by the current leader |
| `lease.pool_size` | `2` | warm instances; each one costs one pod-worth of memory when idle. `0` is a real value: no warm capacity, every acquire provisions on demand |
| `provider.ready_timeout` | `120s` | raise for slow images (cold layer pulls) |
| `provider.run_as_root` | `false` | workload instances: by default they run as non-root with all capabilities dropped and `RuntimeDefault` seccomp; set true only for an image whose entrypoint genuinely needs uid 0 |
| `ssh.host_key_policy` | `accept-new` | `strict` requires known_hosts; `insecure` is for throwaway instances only |
| `provider.api_group/api_version/resource/object_kind` | — | required for `provision: claims`: the claim API is configuration, never hardcoded |
| `provider.endpoint_field` | `status.sandbox.serviceFQDN` | where a claim-shaped API exposes its SSH address; a bare host gets `:22`. Only a default — set it to your API's path |
| `provider.image` | — | `provision: workloads`: any image that runs sshd and trusts the pool key |
| `command.acquire/release/list` | — | `provision: command`: the program that creates, destroys and (optionally) lists instances |

Warm capacity is reported as `byre_pool_warm{backend=...}` against `byre_pool_target{backend=...}`. A pool
that never reaches its target means `Create` is failing (image pull, quota, missing template) — check the
gateway log for `pool warm failed` and `byre_pool_fill_errors_total`.

## Flags

| flag | default | meaning |
|---|---|---|
| `-config` | `config.yaml` | the configuration file |
| `-listen` | whatever the file says | overrides `listen` for one run: `-listen 127.0.0.1:2223` |
| `-check-config` | off | validate, print every violation, exit 2 on any |
| `-shutdown-delay` | `2s` | keep accepting this long after SIGTERM before dropping sessions, so the Service stops routing here first. It lives in the binary, not a `preStop` hook: the prebuilt image is `FROM scratch` and has no shell to `sleep` with |
| `-drain-timeout` | `30m` | how long `POST /drain` keeps live SSH connections open before closing them. `0` disables connection draining: the drain returns at once and closes sessions, like an immediate shutdown |
| `-allow-ephemeral-hostkey` | off | run without `host_key` (tests only: the fingerprint changes on every restart) |
| `-version` | off | print the version stamped into the binary |

```sh
byre -config /etc/byre/config.yaml -listen 127.0.0.1:2223   # second port, same config, no edit
```

## Logs

One line per event, JSON. The messages below are the ones the binary actually emits:

```json
{"level":"INFO","msg":"session open","identity":"a1b2c3d4e5f60718","backend":"k8s-claims","instance":"byre-4k2p9"}
{"level":"INFO","msg":"session closed","identity":"a1b2c3d4e5f60718","instance":"byre-4k2p9"}
{"level":"INFO","msg":"lease released","identity":"a1b2c3d4e5f60718","backend":"k8s-claims","instance":"byre-4k2p9","reason":"expired"}
{"level":"WARN","msg":"stale-binding","identity":"a1b2c3d4e5f60718","backend":"k8s-claims","instance":"byre-4k2p9","reason":"instance no longer exists","cause":"...","action":"lease dropped; the next connection provisions a replacement"}
{"level":"WARN","msg":"cannot reach instance","identity":"a1b2c3d4e5f60718","instance":"byre-4k2p9","error":"dial ..."}
{"level":"INFO","msg":"lease replaced after the instance disappeared","identity":"a1b2c3d4e5f60718","backend":"k8s-claims","old_instance":"byre-4k2p9","new_instance":"byre-7xw2m"}
{"level":"INFO","msg":"lease address refreshed","identity":"a1b2c3d4e5f60718","backend":"k8s-claims","instance":"byre-4k2p9","old":"sandbox-2b47c.ns.svc:22","new":"sandbox-vk77n.ns.svc:22"}
{"level":"WARN","msg":"instance discarded at adoption","backend":"k8s-claims","instance":"byre-warm1","reason":"no identity annotation (stale warm capacity)"}
```

There is no per-session duration field: a session's length is the distance between its `session open` and
`session closed` timestamps. `lease released` carries `reason` (`expired` or `invalidated`) because "the
client went idle" and "the instance was broken" are different operational events, and `stale-binding` is
the line that says a lease was dropped before its client came back — the next connection provisions a
replacement instead of being handed an error.

Identities appear as the first 16 characters of the fingerprint — enough to correlate, not enough to
reconstruct a key.

## Common symptoms

| symptom | likely cause | action |
|---|---|---|
| client's files vanish between commands | `lease.ttl` shorter than the client's idle timeout, or the client opens connections the gateway treats as new identities | raise `ttl`; check that the client uses one key everywhere |
| many instances, one client | client rotates keys, or authenticates with several keys | prefer one key per identity: the identity *is* the fingerprint, and `aliases` are log labels only — they never route two keys to one lease |
| instance never reclaimed | `grace` very large, or a channel leaked (session kept open) | inspect `/metrics` (M3); kill the lease manually via the backend |
| `unable to authenticate` after a key change | new fingerprint not in `identities` | add it (append), reload |
| startup exits with a long error list | configuration violations | fix every listed item; do not "fix one and retry" |
| instance exists in the cluster but nothing references it | an `Acquire` returned an unusable instance, or adoption found a duplicate identity annotation | check `byre_instances_discarded`; the driver should have released it — file a bug if it did not |
| claim (or pod) is READY, but every reconnect dies with `Broken pipe` and no instance is ever replaced | the object behind the claim was deleted and rebuilt under a new name, so the lease's cached address no longer resolves; `Alive` sees only the claim | upgrade to a build with the address refresh (ADR-0015). Check with `kubectl get sandboxclaim <name> -o jsonpath='{.status.sandbox.serviceFQDN}'` against the address in the gateway's `session open` line; they differ when this is happening, and `lease address refreshed` marks the recovery |

## Running more than one replica

One replica is the default and needs nothing extra. A second is supported, but only with leader election
(ADR-0016): without it both replicas adopt the same object for the same identity and hand it to two clients,
and every process's own log looks correct while that happens.

Three preconditions, each of which fails loudly instead of degrading:

1. **`ha.enabled: true`** in the config. The holder of the Lease allocates; every other replica forwards the
   connection to it before the SSH handshake.
2. **RBAC for `coordination.k8s.io/leases`** — `get`, `create`, `update`. `deploy/rbac.yaml` has it. Without
   it no replica ever takes the lease, so every connection is refused.
3. **A host key every replica can read.** Two replicas with different keys make clients fail strict
   `known_hosts` checking about half the time. A `ReadWriteOnce` PVC cannot be mounted twice: put the key in
   a Secret (`deploy/hostkey-secret.example.yaml`) and mount it where `host_key` points.

`overlays/ha/` is that entire configuration as one overlay — two replicas, the Secret mount, a config with
`ha.enabled`, and the disruption budget that stops a drain taking both:

```sh
kustomize build overlays/ha | kubectl apply -f -
```

It is deliberately not a bare `--replicas=2`: scaling without the Secret gives the second pod a different host
key, and scaling without `ha.enabled` gives two writers. Each of those starts cleanly and fails quietly later,
which is why the overlay exists instead of a sentence telling you to scale.

Which replica leads, and where the others send connections:

```sh
kubectl -n byre-system get lease byre-leader -o jsonpath='{.spec.holderIdentity}'
# byre-5849d4dfb8-vmgqr|10.42.2.146:2222     <- pod name | the address followers dial
curl -s http://<pod-ip>:8099/metrics | grep byre_leader_
```

`byre_leader_elected_total` climbing on **both** pods is the signature of a flapping lease — the thing this
design most needs to make visible. One stable leader and one follower with zero elections is the healthy
shape.

Two behaviours worth knowing:

- **An open SSH session stays on the pod that started it.** The election coordinates *allocation*, not the
  routing of sessions already open: a client that connected to the follower has its whole session on the
  leader, so restarting the leader ends that session. Clients reconnect and re-attach to the same instance,
  because the lease survives in the store. During a drain (see
  [Restarting or upgrading safely](#restarting-or-upgrading-safely)) the departing pod keeps serving its
  live sessions while the Lease moves to a peer.
- **During a leader change, connections can be refused** for up to one `lease_duration` (15s by default)
  while the old holder's readiness is re-evaluated and the new one publishes itself. The window is bounded,
  and a client retries through it. `POST /drain` shortens it: the draining leader writes an empty holder
  identity and marks itself draining, so a peer takes over in about one retry period (~2s) instead of
  waiting out the lease, and the draining pod refuses new connections instead of forwarding them.

## Restarting or upgrading safely

1. The new process adopts live leases first and destroys unannotated (stale pool) objects second, then
   refills the pool. Expect `byre_leases_adopted` to be non-zero when clients were connected, and
   `byre_instances_discarded` to account for every object it could not own (no identity annotation, a
   duplicate identity, or a description that cannot be dialled).
2. Compare `byre_leases_active + byre_leases_adopted_pending` with the value of `byre_leases_active`
   before the restart. An adopted lease has no connection yet, so it is idle by definition; comparing
   `active` alone always reads zero and cannot tell a healthy restart from a lost table.
3. **An adopted lease that no client reclaims is destroyed after `ttl + grace`** (660s with the defaults),
   exactly like any other idle lease. That is the documented contract: reconnect inside the window.
4. **Only `claims` and `workloads` survive a restart.** Their instances carry the identity as an
   annotation, so the new process can read it back. An `endpoints` backend keeps ownership in memory
   only: after a restart every endpoint is up for grabs and the next connection is round-robined as if
   nothing had happened. Nothing breaks — but a client that held a tree on one host is now on another.
5. A client that reconnects during this window keeps its instance. A client whose lease had already
   expired gets a new one — that is the documented contract, not a regression.
6. Watch `byre_pool_warm{backend=...}` return to `byre_pool_target{backend=...}`; a pool that stays at 0
   means `Create` is failing — the gateway logs `pool warm failed` every 15s, counts it in
   `byre_pool_fill_errors_total`, and `/readyz` stays red.
7. An instance is bound to an object UID as well as a name. If the object behind a lease was deleted and
   recreated, the gateway logs `stale-binding` and does **not** hand the replacement to the old client; the
   leftover is reclaimed as unbound capacity.
8. **A plain rollout still ends every SSH connection, but not instantly.** On SIGTERM the process keeps
   accepting for `-shutdown-delay` (default 2s) — the window in which the Service stops routing here —
   and then closes the listener and every live session. Without a drain there is no hand-off: an ordinary
   `kubectl rollout restart` or `set image` ends every live session, including an `ssh -L` tunnel. Pods
   therefore exit in seconds instead of waiting out `terminationGracePeriodSeconds`, which is the ceiling,
   not the expected duration.
9. **Drain before replacing a pod when sessions must survive the rollout.** `POST :8099/drain` on the pod
   you are about to replace requires the admin Bearer token (in builds that carry the management API):

   ```sh
   curl -fsS -X POST -H "Authorization: Bearer $BYRE_ADMIN_TOKEN" http://<pod-ip>:8099/drain
   ```

   It returns `202` with JSON `{"status":"draining","request_id":"..."}`. Without `BYRE_ADMIN_TOKEN`
   configured on the target it fails with `503 admin_disabled`; with a token configured, omitting or
   mistyping it fails with `401 unauthorized` (and the pod does not start draining). A `202` response
   starts the hot-upgrade sequence in that process:
   - `/readyz` goes 503 immediately (Service stops sending new traffic here).
   - New SSH connections to that pod are closed before the handshake; a drained pod neither serves a new
     connection locally nor forwards it to a peer.
   - The leader releases the Lease (empty holder identity) at once, so a peer or the new-version pod takes
     over in about one retry period (~2s) and new sessions land there.
   - Existing sessions are untouched: commands, extra channels and `-L`/`-R` tunnels keep running on the
     instance they were bound to. The process stays up while `byre_ssh_live_conns > 0`.
   - The process exits with 0 once `byre_ssh_live_conns` reaches 0, or after `-drain-timeout`
     (default 30m; `0` disables connection draining and closes immediately). A SIGTERM arriving during a
     drain (k8s deleting the pod) does not cut sessions after `-shutdown-delay`: it keeps draining until
     the same drain budget ends.
   For a rolling update that keeps every session, run the Deployment with `maxSurge: 1` (or more),
   `maxUnavailable: 0`, a disruption budget of `minAvailable: 1`, and
   `terminationGracePeriodSeconds` at least `-drain-timeout` (so a deletion cannot SIGKILL a pod before
   its drain budget runs out). Draining refuses new sessions on the old pod and new lease allocation only
   happens on the current leader: a client that reconnects during the drain reaches the new pod through
   the Service. Two limits worth stating: an `ssh -L` tunnel or session still open at `-drain-timeout`
   is closed then, and the new leader's reaper ages the old pod's still-open leases by `ttl + grace`
   from the last store touch (about 7m with defaults), so sessions meant to outlive that window need a
   larger `ttl`/`grace` or a shorter `-drain-timeout`. Metrics `byre_draining` and
   `byre_ssh_live_conns` show the drain state and remaining connections.

More symptoms, with the log lines that identify each one: [troubleshooting.md](troubleshooting.md).

## Smoke test against a running gateway

`make` and the script are the same thing; the script is what CI would call if it had a gateway.

```sh
BYRE_CFG=config.yaml BYRE_KEY=path/to/client_key test/e2e/run.sh
make e2e CONFIG=config.yaml KEY=path/to/client_key          # identical
# add --ttl-ok (script) to include the 320s idle-reconnect check
# add --allow-na to tolerate checks that cannot be evaluated (see below)
```

Without `BYRE_CFG` and `BYRE_KEY` (or `CONFIG`/`KEY`) the script prints `No target given` and exits 2 —
that is the whole content of `make e2e` on its own. The `kind`-based variant is `test/e2e/k8s.sh`, which
the `e2e` job of `.github/workflows/ci.yml` runs on a runner with a container runtime; the Gitea runner
has none and reports a skip.

It asserts against a gateway that is already running: same instance across reconnects, `-L` reaching the
instance's own sshd on its port 22, and the adoption and pool counters. Because of that `:22`, a lab whose
endpoints listen on other ports fails the tunnel check — that is the harness, not byre. It is the same
sequence recorded in `docs/acceptance/`.

A check that cannot be evaluated is reported as `N/A` and makes the run exit non-zero: AC5 (adoption) can
only be observed after a restart that adopted live instances, so running the script against a gateway that
has not restarted does not evidence AC5. `--allow-na` exists for a run that explicitly does not claim
those checks — a green `--allow-na` run is not evidence for them.

## Upgrading

1. `byre -check-config` with the new binary against the current file.
2. Roll the Deployment; the manager adopts live instances on startup (ADR-0002 consequences). If live
   sessions must survive the rollout, drain each old pod first (`POST :8099/drain`) as described in
   [Restarting or upgrading safely](#restarting-or-upgrading-safely) item 9. Note that this management
   change makes `/drain` require `Authorization: Bearer` where v1.3.0 accepted anonymous calls: create
   the admin Secret and configure `BYRE_ADMIN_TOKEN` (or `admin.existingSecret` in Helm) **before** the
   rollout and add `-H "Authorization: Bearer $BYRE_ADMIN_TOKEN"` to every upgrade script or runbook.
3. Watch `byre_leases_active + byre_leases_adopted_pending` return to the previous value of
   `byre_leases_active`; a permanent drop means adoption failed and instances are being recreated under
   clients that still hold state.

## Uninstalling

Delete the Deployment and Service, then delete instances carrying `byre/managed=true`. Static hosts
are untouched by design: the gateway never destroys what it did not create.
