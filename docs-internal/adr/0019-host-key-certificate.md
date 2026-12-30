# ADR-0019 — Host certificates make rotation a re-sign, not a client cutover

- Status: accepted
- Date: 2026-12-30
- Deciders: maintainers
- Fixes: issue #1 (host key replacement has no dual-trust window)

## Context

ADR-0006 made the host key durable and rotation deliberate: replace the file, restart, and every
strict client runs `ssh-keygen -R` and re-pins. That is correct — a changed key is indistinguishable
from an impersonation — but it has no dual-trust window. Between the restart and the last client
update, every client that has not re-pinned is locked out, and the operator must touch every client.
For a gateway whose clients are agent profiles on many machines, that cutover is the expensive part
of rotation, and it repeats on every rotation.

## Decision

An optional `host_key_cert` names an OpenSSH host certificate whose certified public key is exactly
`host_key`. When set:

- The front end builds `ssh.NewCertSigner(cert, hostSigner)` and registers **only** the certificate
  signer. The certificate is the offered host identity.
- Validation (`-check-config` and startup) requires `host_key`, requires the file to parse as an
  OpenSSH host certificate, and requires its certified key to equal the host key's public key. A
  mismatch fails with both fingerprints named.
- `loadOrCreateHostKey` is unchanged: a missing host key is still generated and persisted on first
  start. A certificate cannot certify a key that does not exist yet, so validation says so instead
  of letting the first start fail on a mismatch.

The rollout is a client-side dual-trust window, in this order:

1. Generate a CA once (`ssh-keygen -t ed25519 -f host_ca`). Sign the gateway's host key public half
   (`ssh-keygen -s host_ca -I byre-gateway -h -n <hostname> id_ed25519.pub`).
2. While the gateway still presents the plain key, every client adds one known_hosts line:
   `@cert-authority [<host>]:<port> <host_ca.pub>`. The plain entry keeps working; the CA line is
   inert until a certificate is presented.
3. Set `host_key_cert` and restart. CA-pinned clients accept the certificate. A plain known_hosts
   entry does not accept a presented certificate, so step 2 must be complete first.

Rotating later is: new host key, sign with the same CA, replace both files, restart. No client
changes. The handbook's hard-cutover procedure remains for deployments without a certificate.

## Consequences

- The CA private key becomes the trust anchor: anyone holding it can mint a gateway identity that
  every pinned client accepts. It belongs offline or in a secret store, not on the gateway.
- Certificates expire (`ssh-keygen -V`). Renewal is a re-sign with the same CA — the same zero-touch
  step as rotation — but an expired certificate fails every handshake, so the validity window is an
  operational calendar item.
- Revoking trust means removing the `@cert-authority` line (or rotating the CA), not chasing
  individual key pins.
- The chart needs no change: `host_key_cert` is optional and reaches the process through the config
  file (the chart's ConfigMap values or `config.existingConfigMap`). The certificate file is mounted
  beside the host key — in the same Secret for multi-replica deployments.
- Tests: a CA-pinned client completes a handshake and a session against a certificate-presenting
  gateway; a plain known_hosts entry refuses the same certificate; a re-signed new key is accepted
  by the same CA pin; mismatched, missing, unparsable, plain-key and user-certificate files fail
  validation and startup (`internal/sshfront/hostkey_cert_test.go`,
  `internal/config/hostkey_cert_test.go`).

## Alternatives rejected

| alternative | why not |
|---|---|
| disable host key checking on clients | removes the only defence against an impersonated gateway (already rejected in ADR-0006) |
| offer two plain host keys of the same algorithm | SSH negotiates one host key by algorithm type: the server presents one key for the negotiated algorithm and the client checks that one. There is no "try the other key" fallback, so a second ed25519 key creates no window |
| register the certificate signer and the plain signer together | OpenSSH clients propose certificate host-key algorithms before plain ones, so a client holding only the old plain known_hosts entry still negotiates the certificate and refuses it. Offering both changes nothing for the clients the window exists to protect, and adds a second host identity to audit |
| treat the gateway like a managed instance (accept-new + replace the stale line) | that policy exists for pods byre creates and recreates; the gateway is operator-provisioned, and a changed key there is exactly the event known_hosts exists to catch |
