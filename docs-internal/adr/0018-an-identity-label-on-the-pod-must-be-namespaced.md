# ADR-0018 — An identity label on a sandbox pod has to be namespaced

- Status: accepted, 2026-12-02
- Fixes: the delivery mechanism shipped in 0.8.5 (`identities[].labels` → `additionalPodMetadata`)
- Found by: every new claim in the live cluster came back `Ready=False, reason=InvalidMetadata` after
  `identities[].labels` was added; one identity could not get a sandbox at all

## The decision

An operator's per-identity label reaches the pod through `SandboxClaim.spec.additionalPodMetadata` and
must carry a domain the sandbox controller allows. The default is `sandbox.users.io`, so the documented
key is `sandbox.users.io/profile: <identity>`. A second map, `identities[].annotations`, is delivered the
same way for keys that should stay unqualified (`hermes.profile`), because annotations are not subject to
the allowlist.

`config.Load` validates both maps against the controller's rules, and `provider.allowed_label_domains`
exists so a cluster that widened the allowlist can say so without patching byre.

## Why

The upstream check, in `extensions/controllers/sandboxclaim_controller.go`, runs before the claim is
reconciled and rejects the **whole claim**, not the offending key:

```go
parts := strings.SplitN(key, "/", 2)
domain := ""
if len(parts) > 1 {
    domain = strings.ToLower(parts[0])
} else if isLabel {
    return fmt.Errorf("label %q must have a domain prefix …", key)
}
```

So `hermes.profile` has no domain at all: the function returns before the allowlist is consulted. That
makes "add `hermes` to `allowed-label-domains`" — the remedy the first version of this feature
documented — structurally impossible, and the failure looks like a connectivity problem ("brand cannot
connect"), not a label problem.

Annotations take the other branch: only `kubernetes.io`, `k8s.io` and `agents.x-k8s.io` are blocked, so
an unqualified annotation is legal. That is the only way to keep the exact key a runbook already greps.

## Why not the alternatives

**Let the operator add a domain to the allowlist.** Cannot work for a key without a prefix (above), and
requiring a cluster-policy change to write one label is a bigger ask than naming the key correctly.

**Have byre label the pod after the controller creates it.** Correct, but it needs `pods/patch` for the
gateway and a reconcile loop that keeps the label on pods it did not create, plus a window where a pod
exists unlabelled. The claim-time field already exists and is atomic; use it.

**Only write annotations, drop labels.** Annotations cannot be selected on, so the failure this whole
line of work started from — "eight pods, one constant, no way to tell who holds which" — comes back for
anything scripted. Keep the namespaced label as the selectable fact and the annotation as the readable
one.

**Silently drop keys the controller would reject.** A dropped label is a missing answer discovered at
3am. Failing `-check-config` names the identity, the key and the fix before a rollout.

## Cost

- The allowlist is duplicated: byre's `provider.allowed_label_domains` and the controller's ConfigMap must
  agree. byre cannot read the controller's ConfigMap (no RBAC, and it is read once at startup), so a
  cluster that widens the allowlist has to say so in both places. The default matches upstream's default;
  a cluster that leaves both alone needs nothing.
- A pod's labels are fixed when the pod is created. Existing pods keep the old constant until their claim
  is recycled, so a label check reports them as failures, correctly, until then.
- Two places on the pod carry the identity (label and annotation). That is deliberate: one is
  queryable, the other is greppable, and the values come from one config entry per identity, so they
  cannot drift.
