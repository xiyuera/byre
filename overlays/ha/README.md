# Two replicas

`kustomize build deploy/ha | kubectl apply -f -`

This turns the single-replica Deployment into the mode ADR-0016 describes: one replica holds a
`coordination.k8s.io/v1` Lease and does all the allocation, the other accepts connections and forwards
them to it. A follower keeps no state, so killing it costs nothing; losing the leader costs up to one
`ha.duration` of refused connections while a new one takes the lease.

## What the overlay changes, and why all of it has to change together

| piece | base | overlay | what happens if only this is missed |
|---|---|---|---|
| `replicas` | 1 | 2 | (obviously nothing runs twice) |
| `host-key` volume | PVC `byre-hostkey` (ReadWriteOnce) | Secret `byre-host-key` | the second pod stays `Pending`, or on some CSI drivers it mounts a second copy and the replicas present **different host keys** — a strict `known_hosts` client then fails every other connection |
| `config.yaml` | `ha.enabled: false` | `true` | two replicas both allocate: recovery, reaping and warming run twice on independent schedules. This is the double writer ADR-0010 exists to prevent, and nothing errors — both logs look healthy |
| PodDisruptionBudget | absent | `minAvailable: 1` | a node drain can take both replicas at once, which is a voluntary outage the PDB would have prevented |

## Before you apply

1. **Create the host key Secret once.** This is the step that cannot be automated safely: two replicas
   must agree on one key, and generating it per-pod defeats the point.

   ```sh
   kubectl -n byre-system create secret generic byre-host-key \
     --from-file=ssh_host_ed25519_key=/path/to/ssh_host_ed25519_key
   ```

   Reusing the key from an existing single-replica deployment means copying it out of the PVC first;
   see `deploy/hostkey-secret.example.yaml`. Clients that pinned the old fingerprint keep working.

2. **Replace the config.** `overlays/ha/config.yaml` is `config.example.yaml` with `ha.enabled: true` and
   nothing else filled in — put your real backends, identities and keys in it. Two values matter most:

   - `ha.namespace` — where the Lease lives. Keeping it equal to the backend namespace means one place
     to look when you are asking "who is writing".
   - `ha.duration` — also the ceiling on how long a connection is refused after the leader dies. The
     default is generous; a shorter value recovers faster at the cost of more churn on a flaky network.

3. **Check the RBAC is applied.** `deploy/rbac.yaml` grants `coordination.k8s.io/leases` get/create/update.
   Without it every replica fails to acquire and `/readyz` stays not-ready — which is the intended
   failure, but it looks like a crash loop if you only read `kubectl get pods`.

## Verifying it actually works

`/readyz` answers with the role, so this needs no log reading:

```sh
for ip in $(kubectl -n byre-system get pods -l app.kubernetes.io/name=byre \
              -o jsonpath='{.items[*].status.podIP}'); do
  printf '%s  ' "$ip"; kubectl -n hermes get lease byre-leader -o jsonpath='{.spec.holderIdentity}'; echo
  curl -s "http://$ip:8099/readyz"; echo
done
```

Exactly one address answers `ready: pool target …` (the leader) and the other answers
`ready: follower of <addr>`. If both answer as followers, no replica holds the lease yet — wait one
`ha.duration`; if it persists, check the RBAC and that `ha.namespace` matches where you are looking.

The forwarding counter proves the follower is doing work rather than idling:

```sh
curl -s "http://<follower-ip>:8099/metrics" | grep byre_forwarded_total
```

## Going back to one replica

```sh
kubectl -n byre-system scale deploy/byre --replicas=1
```

With `ha.enabled: true` and one replica, that replica elects itself and behaves exactly as the
single-replica mode did: same allocation path, one extra Lease object nobody contends for. Leave the
Secret in place — it holds the same host key the PVC did.
