# Reading an instance's identity from the cluster

Until 2026-11-20 the only place an identity was recorded was one annotation on the claim
(`byre.io/identity`, the client's key fingerprint). Everything else was a constant: the SandboxTemplate
put `hermes.profile: default` on every pod regardless of who held it, so `kubectl get pods` showed a
pool of identical sandboxes and the reasonable-but-wrong conclusion was "the default profile is running
twice".

Three changes make it visible: the claim carries the label (byre), the template stops claiming to know
it (a constant is worse than nothing), and the controller's label-domain allowlist admits the key.
See "Getting it onto the pod" for the last one.

## What byre writes now

On every object it binds (claim or pod):

| key | kind | value |
|---|---|---|
| `byre.io/identity` | annotation | the exactly-normalised fingerprint |
| `byre.io/identity-ref` | label | the same value transliterated for label syntax (`+`→`-`, `/`→`_`, `=` dropped) |
| `byre.io/instance`, `byre.io/uid` | annotations | the object's name and UID |
| anything under `identities[].labels` | labels | operator-declared, for example `hermes.profile: eng` |

Config:

```yaml
identities:
  - fingerprint: "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE"
    backend: sandbox
    aliases: ["eng"]
    labels:
      hermes.profile: eng        # written on every object this identity leases
```

Keys are validated at load: a value Kubernetes would reject fails `-check-config` instead of the first
`Acquire`, hours later. Labels under `byre.io/` and `app.kubernetes.io/managed-by` are reserved.

So the claim is answerable on its own:

```sh
kubectl -n hermes get sandboxclaims \
  -o custom-columns='CLAIM:.metadata.name,IDENT:.metadata.annotations.byre\.io/identity,PROFILE:.metadata.labels.hermes\.profile'
kubectl -n hermes get sandboxclaims -l hermes.profile=eng
```

## Getting it onto the pod

With `provision: claims`, byre creates a claim and the sandbox controller builds the pod from the
SandboxTemplate. byre does not own the pod, so it cannot label it directly. The supported route is
the claim's `spec.additionalPodMetadata.labels`, which byre fills from `identities[].labels` at claim
creation and the controller merges into the pod. The template must not carry a constant identity
label: a merge with a different value is rejected outright, and the same value for every pod is the
defect this exists to remove.

Three things have to agree, and each one is a separate owner's decision:

1. **byre**: `identities[].labels` contains the key, for example `hermes.profile: eng`.
2. **The template**: no constant for that key. Keep only identity-free labels
   (`app.kubernetes.io/part-of: hermes-sandbox`).
3. **The controller**: its label-domain allowlist contains the key's domain. The default is
   `sandbox.users.io`, and `hermes.profile`'s domain is `hermes`, so without this the claim is
   rejected with `label domain "hermes" is not in the allowlist`.

```sh
# 3. the allowlist lives in a ConfigMap the controller mounts (optional, so it may not exist yet)
kubectl -n agent-sandbox-system get cm agent-sandbox-config -o yaml || echo "absent: default allowlist"
```

To allow the operator's key, add the domain and restart the controller:

```sh
kubectl -n agent-sandbox-system create configmap agent-sandbox-config \
  --from-literal=allowed-label-domains='sandbox.users.io,hermes'
kubectl -n agent-sandbox-system rollout restart deploy/agent-sandbox-controller
```

The allowlist is read once at startup, so the restart is required, not cosmetic. If changing cluster
policy is not acceptable, use a key whose domain is already allowed (`sandbox.users.io/profile`) and
filter on that instead — but then the label on the claim and the label on the pod are different
names, which is a worse thing to explain at 3am.

Verify with the pod, not the claim:

```sh
kubectl -n hermes get sandboxclaims \
  -o custom-columns='CLAIM:.metadata.name,SANDBOX:.status.sandbox.name,IDENT:.metadata.annotations.byre\.io/identity'
kubectl -n hermes get pods -l 'app.kubernetes.io/part-of=hermes-sandbox' \
  -o custom-columns='POD:.metadata.name,PROFILE:.metadata.labels.hermes\.profile'
```

Every pod should show its own identity, or nothing (a warm pod that no identity holds yet). A pod
that says `default`, `sbx-eng`, or any other constant has not been migrated.

### If the controller predates `additionalPodMetadata`

`kubectl explain sandboxclaim.spec.additionalPodMetadata` answers this without guessing: an empty
result means the field is not in the installed CRD, and byre's claim will be rejected if it sends it.
Delete the constant from the template anyway, and attribute in two hops:

```sh
# claim → sandbox
kubectl -n hermes get sandboxclaim -l hermes.profile=eng \
  -o custom-columns='CLAIM:.metadata.name,SANDBOX:.status.sandbox.name,IDENT:.metadata.annotations.byre\.io/identity'
# sandbox → pod
kubectl -n hermes get pods -l agents.x-k8s.io/sandbox=<sandbox-name>
```

Also worth keeping: distinct pool pods are *expected*. `lease.pool_size` warm instances exist before any
identity claims them, so several sandboxes with no identity is normal; the defect was never the count, it
was that a bound one could not be told from an unbound one.

## What this does not solve

Identity on the object says who holds the instance. It says nothing about whether a client that
reconnects got the *same* instance — see `docs/lease-instance-identity.md` for that question and why it
is client work.
