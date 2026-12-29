# Monitoring and troubleshooting byre

Use this reference when byre is already deployed and the user asks to inspect leases, diagnose
connections, or verify a rolling upgrade.

## Health, metrics and status

The gateway HTTP listener is `:8099` by default (the Helm service maps it according to the chart
values). Endpoints:

- `/healthz` and `/readyz`: liveness and readiness probes.
- `/metrics`: Prometheus metrics for leases and gateway operation.
- `/status`: lease and gateway state. Admin and management endpoints require the configured
  management token when token protection is enabled; pass the token the user authorized you to use
  and never print it.
- `/ui/`: the bilingual web console (lease list, pool and instance details, management views).

Like `/status` and `/metrics`, the read side of the console has no login of its own by default, so
reach it over a ClusterIP or `kubectl port-forward` rather than exposing it on a public
LoadBalancer.

To check a listener on a remote machine without guessing ports, inspect the container, Service and
port mapping first (`docker port <container>`, `kubectl -n <ns> get svc,endpoints`).

## Lease semantics to check before declaring a bug

- Identity comes from the client's public key. Two different keys are two different identities and
  get different instances, even from the same source IP or user name.
- A lease ends after `ttl` (default 600s) plus `grace` (60s) of idle time. Reconnects inside `grace`
  (for example a client's 300s `ControlPersist` timeout) reuse the same instance.
- Open SSH sessions belong to the gateway pod that accepted them: in a multi-replica `ha.enabled:
  true` deployment, draining or restarting one replica affects its open SSH sessions, and an
  existing session does not migrate to another pod.
- With `lease.store: crd`, leases live in `ByreLease` objects and a restarted gateway re-adopts live
  leases before warming anything. With an in-memory store, a restart rebuilds from identity
  annotations where the backend writes them.

## Common symptoms

- Refused at SSH auth with no helpful banner: expected behavior for an unlisted fingerprint. Check
  the fingerprint the client actually offers (`ssh-keygen -lf <pubkey>` or compare `SHA256` of the
  client's private/public pair) against `identities[].fingerprint` in the running config.
- Connection lands on a different machine than last time: check whether idle time exceeded `ttl` +
  `grace`, or whether a different client key was used (an agent `ssh` with an agent-forwarded key,
  or default `~/.ssh/id_ed25519` instead of the byre identity key). Pass `-o IdentitiesOnly=yes -i
  <key>`.
- Host key verification failure on reconnect: the gateway container/host key was regenerated (byre
  writes a fresh host key to `host_key` on first start inside the container filesystem if it is not
  mounted and persisted). For a real deployment, mount a persistent volume or secret at `host_key`;
  for a throwaway sandbox, remove only that gateway's stale `known_hosts` entry (`ssh-keygen -R
  '[<host>]:<port>'`).
- Quickstart returns 409/conflict or a port bind error on start: another demo or service already
  binds `2222` (or containers from an older run still exist). Inspect with `docker ps -a` and
  `./run.sh status`; never kill processes belonging to the user.
- `byre-cli` exits 255: transport failure (gateway down, port wrong, key not authorized, host key
  mismatch refused). A non-255 exit code is the remote command's own status, including `127` when
  the binary inside the sandbox is missing.

## Non-destructive inspection habits

Read logs (`docker logs <gateway>` or `kubectl logs deploy/... --tail=100`) and status endpoints
before restarting anything. Prefer `./run.sh status` on quickstart and rolling status commands on
Kubernetes (`kubectl -n <ns> rollout status`). Do not delete `ByreLease` objects, restart
controllers or scale statefulsets unless the user asked and you have confirmed it will not drop live
user sessions.
