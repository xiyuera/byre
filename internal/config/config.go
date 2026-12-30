// Package config holds byre's declarative configuration and its validation rules.
//
// The gateway deliberately knows nothing about what an "instance" physically is. A backend declares
// three things and nothing else: how an instance is obtained (claims, workloads, endpoints, or
// command), how it is reached over SSH, and how it is returned. Anything that speaks SSH can
// therefore be described in configuration instead of code.
//
// Validation is strict and fail-fast: unknown fields, unknown provision values, duplicate identities or
// missing required fields abort startup instead of silently falling back to a default.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"
)

// Provision is how an instance comes into existence. These names are deliberately about behaviour,
// not about a product: nothing in this list says "kubernetes".
const (
	ProvisionClaims    = "claims"    // ask a controller to hand one over (any declarative claim API)
	ProvisionWorkloads = "workloads" // create the workload ourselves from an image
	ProvisionEndpoints = "endpoints" // no provisioning: a fixed set of reachable SSH endpoints
	ProvisionCommand   = "command"   // an external program provisions and describes the instance
)

// Defaults applied before validation.
const (
	DefaultListen         = ":2222"
	DefaultTTL            = 600 * time.Second
	DefaultGrace          = 60 * time.Second
	DefaultRetiredGrace   = 10 * time.Minute
	DefaultPoolSize       = 2
	DefaultSSHPort        = 22
	DefaultCommandTimeout = 120 * time.Second
	DefaultReadyTimeout   = 120 * time.Second
)

// Duration is a time.Duration that is written as a string ("360s") in YAML.
//
// It remembers whether the key was present at all. An explicit `ttl: 0s` is a value somebody wrote, and
// substituting the default over it turns a configuration mistake into a working gateway with a
// different lifetime than the file says (F7).
type Duration struct {
	value time.Duration
	set   bool
}

// NewDuration builds a Duration that counts as present. It exists for code and tests that do not come
// from a YAML document.
func NewDuration(d time.Duration) Duration { return Duration{value: d, set: true} }

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var s string
	if err := node.Decode(&s); err != nil {
		return fmt.Errorf("duration must be a string such as \"360s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.value = v
	d.set = true
	return nil
}

// MarshalYAML writes the duration back as the string the file used.
func (d Duration) MarshalYAML() (any, error) { return d.value.String(), nil }

// Std returns the value as a time.Duration.
func (d Duration) Std() time.Duration { return d.value }

// IsSet reports whether the key appeared in the document.
func (d Duration) IsSet() bool { return d.set }

// String implements fmt.Stringer.
func (d Duration) String() string { return d.value.String() }

// Number is an integer that remembers whether the key was present, so that an explicit 0 (which is
// meaningful for pool_size) is not mistaken for a missing key.
type Number struct {
	value int
	set   bool
}

// NewNumber builds a Number that counts as present.
func NewNumber(v int) Number { return Number{value: v, set: true} }

// UnmarshalYAML implements yaml.Unmarshaler.
func (n *Number) UnmarshalYAML(node *yaml.Node) error {
	var v int
	if err := node.Decode(&v); err != nil {
		return fmt.Errorf("expected an integer: %w", err)
	}
	n.value = v
	n.set = true
	return nil
}

// MarshalYAML writes the number back as an integer.
func (n Number) MarshalYAML() (any, error) { return n.value, nil }

// Value returns the configured integer.
func (n Number) Value() int { return n.value }

// IsSet reports whether the key appeared in the document.
func (n Number) IsSet() bool { return n.set }

// Config is the root document.
type Config struct {
	Listen string `yaml:"listen"`
	// HostKey is the SSH host key clients pin. Without it a restart silently changes the fingerprint and
	// every client with strict checking fails; generating one on the fly is fine only for tests, which
	// is why Validate rejects an empty value unless AllowEphemeralHostKey was set on the command line.
	HostKey string `yaml:"host_key"`
	// HostKeyCert is an optional OpenSSH host certificate for the key at HostKey. When set, the
	// gateway presents the certificate instead of the plain key, and clients pin the signing CA
	// rather than the key itself: rotating the host key later is re-signing it with the same CA,
	// with no client-side known_hosts change (ADR-0019). Requires HostKey; the certificate must
	// certify exactly that key.
	HostKeyCert string     `yaml:"host_key_cert"`
	Lease       Lease      `yaml:"lease"`
	HA          HA         `yaml:"ha"`
	Backends    []Backend  `yaml:"backends"`
	Identities  []Identity `yaml:"identities"`

	// AllowEphemeralHostKey is set by the binary from -allow-ephemeral-hostkey, never from YAML: a
	// deployment must not be able to opt out of a stable fingerprint by editing its own config.
	AllowEphemeralHostKey bool `yaml:"-"`
}

// Lease holds the timing and pool parameters of a lease.
type Lease struct {
	TTL   Duration `yaml:"ttl"`   // idle before an instance is reclaimed
	Grace Duration `yaml:"grace"` // extra wait after a disconnect before reclaiming

	// PoolSize is a pointer because 0 is a documented value ("no warm capacity: create on demand")
	// and a plain int cannot tell it apart from "not set". With an int the documented rotation
	// procedure — shrink the pool to 0, replace the key, grow it back — silently did nothing, because
	// the zero was replaced by the default before anyone looked at it.
	PoolSize *int `yaml:"pool_size"`

	// Store selects where the identity → instance binding lives. Empty keeps it in memory, which is the
	// correct mode when nothing is provisioned (`endpoints`, `command`) and there is no second replica
	// to agree with. "crd" persists it as ByreLease objects, so a restart keeps its bindings and a
	// second replica reads the same truth (ADR-0013).
	Store string `yaml:"store"`

	// Namespace is where ByreLease objects are written when Store is "crd". Empty means "the namespace
	// the backends use", which is only accepted when they all agree: two namespaces have no single
	// answer, and guessing one would file the table where nobody looks. Required when no backend
	// provides a cluster client.
	Namespace string `yaml:"namespace"`

	// Kubeconfig is where the store finds the cluster when no backend already has a client: a
	// `command` or `endpoints` backend can still want the lease table in a cluster, because the two
	// questions are independent. Empty means in-cluster credentials. Ignored when a Kubernetes backend
	// is present, since its client is reused.
	Kubeconfig string `yaml:"kubeconfig"`

	// RetiredIdentities lists fingerprints (with or without SHA256:) of identities that USED to belong
	// to this deployment and may be reclaimed once absent from identities. Names are not accepted: a
	// spec.name is a label the deployment that wrote a row chose, and a neighbour sharing the namespace
	// may have used the same name for a different key. Foreign identities must never be listed.
	RetiredIdentities []string `yaml:"retired_identities"`

	// RetiredGrace is how long a retired binding is observed before its instance is released and its
	// lease row deleted. Measured from first observation by the current leader process; default 10m.
	RetiredGrace Duration `yaml:"retired_grace"`
}

// HA coordinates replicas. With more than one, the process that holds the election lease is the only one
// that may create, bind or release an instance; the others forward connections to it (ADR-0010). Without
// it, two replicas adopt the same object for the same identity and hand it to two clients, a failure that
// looks correct in every process's own log.
//
// Off by default: a single replica has nothing to coordinate with, and enabling it requires RBAC for
// coordination.k8s.io/leases plus a host key that every replica shares (a ReadWriteOnce PVC is not one).
type HA struct {
	Enabled bool `yaml:"enabled"`

	// LeaseName is the Lease object holding the election. Empty means DefaultHALeaseName.
	LeaseName string `yaml:"lease_name"`

	// Namespace is where the Lease lives. Empty means lease.namespace, so one Role covers both.
	Namespace string `yaml:"namespace"`

	// Identity is this replica's name in the election. Empty means $POD_NAME, which is the only value that
	// is unique per replica and stable across a restart of that replica.
	Identity string `yaml:"identity"`

	// Address is what a follower dials, "<ip>:<port>". Empty means "$POD_IP:<listen port>". It is
	// published in the Lease only while this replica leads.
	Address string `yaml:"address"`

	// Kubeconfig is where to find the cluster. Empty means in-cluster credentials.
	Kubeconfig string `yaml:"kubeconfig"`

	LeaseDuration Duration `yaml:"lease_duration"`
	RenewDeadline Duration `yaml:"renew_deadline"`
	RetryPeriod   Duration `yaml:"retry_period"`
}

// Defaults for the election. They match what Kubernetes' own control-plane components use: tightening them
// risks two leaders for one renewal window, which ADR-0010 says is far more expensive than a few seconds of
// refusals while a client retries.
const (
	DefaultHALeaseName     = "byre-leader"
	DefaultHALeaseDuration = 15 * time.Second
	DefaultHARenewDeadline = 10 * time.Second
	DefaultHARetryPeriod   = 2 * time.Second
)

// PoolSizeValue returns the pool size after defaults: explicit 0 stays 0.
func (l Lease) PoolSizeValue() int {
	if l.PoolSize == nil {
		return DefaultPoolSize
	}
	return *l.PoolSize
}

// Backend describes one way of obtaining instances.
type Backend struct {
	Name string `yaml:"name"`
	// Provision selects the driver and is the only required discriminator:
	// claims | workloads | endpoints | command.
	Provision string `yaml:"provision"`
	// Type is the pre-0.3 spelling of Provision. It exists so that a stale config fails with a sentence
	// rather than "unknown field", and is rejected when set.
	Type       string   `yaml:"type"`
	Namespace  string   `yaml:"namespace"`  // claims, workloads
	Kubeconfig string   `yaml:"kubeconfig"` // claims, workloads: empty = in-cluster
	Endpoints  []string `yaml:"endpoints"`  // provision: endpoints
	Command    Command  `yaml:"command"`    // provision: command
	Provider   Provider `yaml:"provider"`   // provision: claims, workloads
	SSH        SSH      `yaml:"ssh"`        // every provision kind: how the instance is reached
}

// Command provisions instances by running a program. It is the escape hatch that keeps the gateway
// usable on infrastructure nobody wrote a driver for: cloud instances, Incus/LXD, a CMDB, a queue.
//
// The program prints one JSON object per acquire/list call:
//
//	{"id":"vm-17","addr":"192.0.2.17:22","user":"ci","private_key":"/path/key"}
//
// `user` and `private_key` are optional and fall back to the backend's ssh block. Without a `list`
// command the gateway cannot adopt instances after a restart, so orphans from this backend are the
// operator's problem - stated here rather than discovered later.
type Command struct {
	Acquire []string `yaml:"acquire"`
	Release []string `yaml:"release"`
	List    []string `yaml:"list"`
	Timeout Duration `yaml:"timeout"`
	Env     []string `yaml:"env"` // KEY=VALUE added to every invocation
}

// Provider declares what the instance is and how it is started.
//
// api_group / api_version / resource / object_kind exist so that no CRD is hardcoded: the same binary drives
// any declarative claim API, and the field names are configuration.
type Provider struct {
	// Selectors for a declarative claim API. Which CRD it is, is configuration: the binary knows the
	// shape (create an object, wait for an address in its status), not the product.
	Template      string   `yaml:"template"`
	WarmPool      string   `yaml:"warm_pool"`
	APIGroup      string   `yaml:"api_group"`
	APIVersion    string   `yaml:"api_version"`
	Resource      string   `yaml:"resource"`
	ObjectKind    string   `yaml:"object_kind"`
	EndpointField []string `yaml:"endpoint_field"`

	// Workload creation, when no controller does it for us.
	Image        string   `yaml:"image"`
	StartCommand []string `yaml:"start_command"`

	ReadyTimeout Duration `yaml:"ready_timeout"`

	// RunAsRoot lets a pod instance start as uid 0. Default false: the driver then requires a non-root
	// user with no capabilities and the default seccomp profile.
	RunAsRoot bool `yaml:"run_as_root"`

	// Resources is what an instance pod asks for. Only `provision: workloads` reads it -- with `claims` the
	// pod description belongs to a controller and these fields are its business.
	//
	// Empty means the driver's conservative defaults (10m/32Mi requests, 500m/512Mi limits), which is what an
	// SSH daemon needs and nothing more. Setting it is for images that do real work per session: a default that
	// fits every image would either starve the heavy ones or reserve a node for the light ones.
	//
	// The schema stays strings and this package stays free of Kubernetes types (ADR-0007): the driver parses
	// them at startup and refuses to run on a value it cannot parse, so a typo is a startup error rather than a
	// pod that fails to schedule at the first connection.
	Resources *InstanceResources `yaml:"resources"`

	// Volumes, when set, attaches a persistent claim named after the identity to every instance.
	//
	// It requires provision: workloads — the claims path instantiates a CR whose volume fields are
	// its own, and referencing an existing claim is not something it can express — and it takes the
	// backend out of the warm pool, because a pooled pod exists before anyone knows which identity
	// will claim it.
	Volumes *Volumes `yaml:"volumes"`

	// AllowedLabelDomains mirrors the sandbox controller's allowed-label-domains setting, which it
	// reads once at startup (key of the same name in its ConfigMap; default sandbox.users.io).
	//
	// It is duplicated here for one reason: with provision: claims, identities[].labels travel to the
	// pod through SandboxClaim.spec.additionalPodMetadata, and the controller rejects the whole claim
	// when a label key has no domain prefix or its domain is not on that list (Ready=False,
	// reason=InvalidMetadata). byre cannot read the controller's ConfigMap, so it validates against
	// the same default and refuses to start on a key that would take every new sandbox down. Empty
	// means the controller's default.
	AllowedLabelDomains []string `yaml:"allowed_label_domains"`
}

// LabelDomainDefault is the sandbox controller's fallback allowlist when agent-sandbox-config does
// not set allowed-label-domains. It is the value byre validates against unless a backend overrides it.
const LabelDomainDefault = "sandbox.users.io"

// labelDomains is the allowlist to validate claim-delivered labels against.
func (p Provider) labelDomains() []string {
	out := make([]string, 0, len(p.AllowedLabelDomains))
	for _, d := range p.AllowedLabelDomains {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return []string{LabelDomainDefault}
	}
	return out
}

// InstanceResources is the compute an instance pod requests and is limited to. Strings, not Kubernetes
// quantities: this package must not import the API machinery (ADR-0007), and the only consumer is the
// workloads driver, which parses them once at startup.
//
// Both halves are independent. Requests affect scheduling (a request that no node can satisfy leaves the pod
// Pending with an event that names the resource); limits affect what the pod may use (a limit below what sshd
// needs shows up as an OOM kill on connect, not as a configuration error). Leaving one out keeps the driver's
// default for it.
type InstanceResources struct {
	Requests *ResourceSize `yaml:"requests"`
	Limits   *ResourceSize `yaml:"limits"`
}

// ResourceSize is one side of InstanceResources. An empty field means "keep the default for this resource",
// so `limits: {memory: 1Gi}` raises memory without silently lowering cpu.
type ResourceSize struct {
	CPU    string `yaml:"cpu"`
	Memory string `yaml:"memory"`
}

// IsZero reports whether nothing was configured, which is how the driver decides to keep its defaults.
func (r *ResourceSize) IsZero() bool {
	return r == nil || (r.CPU == "" && r.Memory == "")
}

// SSH is how the gateway reaches an instance.
type SSH struct {
	Port          Number `yaml:"port"`
	User          string `yaml:"user"`
	PrivateKey    string `yaml:"private_key"`
	HostKeyPolicy string `yaml:"host_key_policy"` // strict | accept-new | insecure
}

// Volumes gives every instance a persistent home backed by a claim named after the identity.
//
// This is the alternative to one shared pool disk: one identity, one claim, mounted as an ordinary
// volume. It rules out the warm pool for that backend — a pooled pod is created before its identity
// is known, and a pod's volumes are fixed at creation time — and in exchange it needs no extra
// privileges, no bind mounts and no RWX storage.
type Volumes struct {
	// MountPath is where the claim appears inside the instance.
	MountPath string `yaml:"mount_path"`

	// ClaimName is the claim name template. "{{.Name}}" expands to the identity's stable name.
	ClaimName string `yaml:"claim_name"`

	// StorageClass must name a class that exists in the cluster. There is deliberately no default:
	// guessing one would tie a pod spec to one installation.
	StorageClass string `yaml:"storage_class"`

	// Size is the request, for example "10Gi". Ignored when the claim already exists, so growing it
	// here does not resize anything — that is a separate, deliberate operation.
	Size string `yaml:"size"`

	// AccessMode defaults to ReadWriteOnce. A persistent home is held by one identity's instance at
	// a time by construction, so RWO is the honest request and the one block storage can satisfy.
	AccessMode string `yaml:"access_mode"`
}

// Identity maps a client key to a backend.
type Identity struct {
	Fingerprint string `yaml:"fingerprint"`

	// Name is the stable label a persistent claim is derived from. It outlives the key: rotate the
	// fingerprint and the same home is reattached, which is the whole point of naming the claim
	// after this instead of after the fingerprint.
	//
	// It is optional for backends without volumes. Those fall back to a hash of the fingerprint, so
	// a rotation there means a new (absent) home rather than the old one — acceptable when nothing
	// was persisted, misleading when something was.
	Name string `yaml:"name"`
	// Labels are written on every object this identity leases, next to the binding annotation. They
	// exist so a cluster can say who holds an instance without decoding a fingerprint: an operator puts
	// the label their tooling already filters on, and a SandboxTemplate that propagates labels carries
	// it onto the pod. Empty means "annotation only", which is the old behaviour.
	//
	// With provision: claims the key must carry a domain the sandbox controller accepts (default
	// sandbox.users.io) — a bare key like hermes.profile rejects the whole claim. Use
	// sandbox.users.io/profile and select on that.
	Labels map[string]string `yaml:"labels"`
	// Annotations are delivered to the pod the same way, through the claim's additionalPodMetadata.
	// They exist for the keys a label cannot hold — an annotation may be unqualified and is only
	// checked against upstream's restricted-domain blocklist — so an operator can keep the exact key
	// their runbooks already grep for. They are not selectable; put anything you query in Labels.
	Annotations map[string]string `yaml:"annotations"`

	Backend string   `yaml:"backend"`
	Aliases []string `yaml:"aliases"` // log labels only, never used for routing
}

// Option adjusts what Load accepts beyond the file itself.
type Option func(*Config)

// AllowEphemeralHostKey permits a configuration without host_key. It exists for tests and for
// -check-config of a lab file; a deployment that ships without host_key makes every restart change the
// gateway's fingerprint, which is the failure this project already hit once (ADR-0006).
func AllowEphemeralHostKey(allow bool) Option {
	return func(c *Config) { c.AllowEphemeralHostKey = allow }
}

// Load reads, defaults and validates a configuration file.
func Load(path string, opts ...Option) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config %s: %w", path, err)
	}
	defer f.Close()

	var cfg Config
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true) // unknown keys are a configuration error, not a silent no-op
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return &cfg, nil
}

// ApplyDefaults fills every optional field that the document did not mention. A field that is present
// keeps its value even when that value is zero: `pool_size: 0` means "no warm capacity", and `ttl: 0s`
// must be rejected by Validate rather than quietly replaced by an hour.
func (c *Config) ApplyDefaults() {
	if strings.TrimSpace(c.Listen) == "" {
		c.Listen = DefaultListen
	}
	if !c.Lease.TTL.IsSet() {
		c.Lease.TTL = NewDuration(DefaultTTL)
	}
	if !c.Lease.Grace.IsSet() {
		c.Lease.Grace = NewDuration(DefaultGrace)
	}
	if !c.Lease.RetiredGrace.IsSet() {
		c.Lease.RetiredGrace = NewDuration(DefaultRetiredGrace)
	}
	if c.HA.Enabled {
		if c.HA.LeaseName == "" {
			c.HA.LeaseName = DefaultHALeaseName
		}
		if c.HA.Namespace == "" {
			// The election object and the binding table describe the same deployment; one Role granting both
			// is easier to review than two. Falling back keeps a single namespace in one place.
			c.HA.Namespace = c.Lease.Namespace
		}
		if !c.HA.LeaseDuration.IsSet() {
			c.HA.LeaseDuration = NewDuration(DefaultHALeaseDuration)
		}
		if !c.HA.RenewDeadline.IsSet() {
			c.HA.RenewDeadline = NewDuration(DefaultHARenewDeadline)
		}
		if !c.HA.RetryPeriod.IsSet() {
			c.HA.RetryPeriod = NewDuration(DefaultHARetryPeriod)
		}
	}
	if c.Lease.PoolSize == nil {
		def := DefaultPoolSize
		c.Lease.PoolSize = &def
	}
	for i := range c.Backends {
		b := &c.Backends[i]
		if !b.SSH.Port.IsSet() {
			b.SSH.Port = NewNumber(DefaultSSHPort)
		}
		if strings.TrimSpace(b.SSH.HostKeyPolicy) == "" {
			b.SSH.HostKeyPolicy = "accept-new"
		}
		if !b.Provider.ReadyTimeout.IsSet() {
			b.Provider.ReadyTimeout = NewDuration(DefaultReadyTimeout)
		}
		if b.Provision == ProvisionCommand && !b.Command.Timeout.IsSet() {
			b.Command.Timeout = NewDuration(DefaultCommandTimeout)
		}
	}
}

// Validate checks every invariant and returns all violations at once.
func (c *Config) Validate() error {
	if c.HA.Enabled {
		if c.HA.Namespace == "" {
			return fmt.Errorf("ha.enabled requires ha.namespace or lease.namespace: the election Lease needs a namespace")
		}
		d, r, p := c.HA.LeaseDuration.Std(), c.HA.RenewDeadline.Std(), c.HA.RetryPeriod.Std()
		if d <= 0 || r <= 0 || p <= 0 {
			return fmt.Errorf("ha: lease_duration, renew_deadline and retry_period must all be positive")
		}
		if r >= d {
			return fmt.Errorf("ha.renew_deadline (%s) must be shorter than ha.lease_duration (%s)", r, d)
		}
		if p >= r {
			return fmt.Errorf("ha.retry_period (%s) must be shorter than ha.renew_deadline (%s)", p, r)
		}
	}

	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if strings.TrimSpace(c.HostKey) == "" && !c.AllowEphemeralHostKey {
		fail("host_key is required: without it every restart changes the gateway's fingerprint and every strict client stops connecting " +
			"(use -allow-ephemeral-hostkey only for tests)")
	}
	if c.Lease.TTL.Std() <= 0 {
		fail("lease.ttl must be > 0")
	}
	if c.Lease.Grace.Std() < 0 {
		fail("lease.grace must be >= 0")
	}
	if c.Lease.RetiredGrace.Std() < 0 {
		fail("lease.retired_grace must be >= 0")
	}
	if c.Lease.PoolSizeValue() < 0 {
		fail("lease.pool_size must be >= 0")
	}
	switch c.Lease.Store {
	case "":
		// In-memory: correct when nothing is provisioned and no second replica exists.
	case "crd":
		// Writing ByreLease objects needs a cluster client, which only comes from a Kubernetes
		// backend. A config with nothing but endpoints/command backends would start fine and then
		// fail on the first acquire, which is the worst possible time to learn this.
		clustered := false
		for _, b := range c.Backends {
			if b.Provision == ProvisionClaims || b.Provision == ProvisionWorkloads {
				clustered = true
				break
			}
		}
		if !clustered && strings.TrimSpace(c.Lease.Namespace) == "" {
			fail("lease.store is %q but no backend provisions Kubernetes objects and lease.namespace is empty: "+
				"set lease.namespace, or leave lease.store empty to keep the table in memory", c.Lease.Store)
		}
	default:
		fail("lease.store must be empty (in-memory) or \"crd\", got %q", c.Lease.Store)
	}
	if len(c.Backends) == 0 {
		fail("at least one backend is required")
	}
	if p := strings.TrimSpace(c.HostKey); p != "" {
		// Checked here rather than at startup: a path that cannot be written is a first install that
		// dies halfway (the process cannot persist the key it just generated), and -check-config exists
		// to catch exactly that before a rollout.
		if err := checkHostKeyPath(p); err != nil {
			fail("host_key: %v", err)
		}
	}
	if p := strings.TrimSpace(c.HostKeyCert); p != "" {
		if strings.TrimSpace(c.HostKey) == "" {
			fail("host_key_cert requires host_key: the certificate must certify the gateway's host key")
		} else if err := checkHostKeyCert(c.HostKey, p); err != nil {
			fail("host_key_cert: %v", err)
		}
	}

	names := map[string]bool{}
	backendByName := map[string]Backend{}
	for i, b := range c.Backends {
		where := fmt.Sprintf("backends[%d]", i)
		if strings.TrimSpace(b.Name) == "" {
			fail("%s: name is required", where)
		} else if names[b.Name] {
			fail("%s: duplicate backend name %q", where, b.Name)
		}
		names[b.Name] = true
		backendByName[b.Name] = b

		if strings.TrimSpace(b.Type) != "" {
			fail("%s (%s): backend.type was replaced by backend.provision (%s|%s|%s|%s); the value %q is not used",
				where, b.Name, ProvisionClaims, ProvisionWorkloads, ProvisionEndpoints, ProvisionCommand, b.Type)
		}
		validateProvision(where, b, fail)
		validateVolumes(where, b, fail)

		if strings.TrimSpace(b.SSH.User) == "" {
			fail("%s (%s): ssh.user is required", where, b.Name)
		}
		if strings.TrimSpace(b.SSH.PrivateKey) == "" {
			fail("%s (%s): ssh.private_key is required", where, b.Name)
		}
		if port := b.SSH.Port.Value(); port < 1 || port > 65535 {
			fail("%s (%s): ssh.port %d out of range", where, b.Name, port)
		}
		switch b.SSH.HostKeyPolicy {
		case "strict", "accept-new", "insecure":
		default:
			fail("%s (%s): unknown ssh.host_key_policy %q (want strict|accept-new|insecure)", where, b.Name, b.SSH.HostKeyPolicy)
		}
	}

	seen := map[string]bool{}
	seenNames := map[string]bool{}
	for i, id := range c.Identities {
		where := fmt.Sprintf("identities[%d]", i)
		fp, err := NormalizeFingerprint(id.Fingerprint)
		if err != nil {
			fail("%s: %v", where, err)
			continue
		}
		if seen[fp] {
			fail("%s: duplicate fingerprint %s", where, fp)
		}
		seen[fp] = true
		if id.Backend == "" {
			fail("%s (%s): backend is required", where, fp)
		} else if !names[id.Backend] {
			fail("%s (%s): unknown backend %q", where, fp, id.Backend)
		}

		if n := strings.TrimSpace(id.Name); n != "" {
			if seenNames[n] {
				// Two fingerprints sharing a name would share a claim, which is a shared home for
				// two agents pretending to be one.
				fail("%s (%s): duplicate name %q", where, fp, n)
			}
			seenNames[n] = true
			if err := checkClaimLabel(n); err != nil {
				fail("%s (%s): name: %v", where, fp, err)
			}
		} else if b, ok := backendByName[id.Backend]; ok && b.Provider.Volumes != nil {
			// A hash fallback here would look like it worked and would silently hand this identity a
			// different home after the next key rotation.
			fail("%s (%s): name is required on backend %q, which sets provider.volumes — the claim is "+
				"named after it, so without a name a key rotation silently means a different home",
				where, fp, id.Backend)
		}
		// A claim is created for one identity, so these labels and annotations can be written before
		// the controller builds the pod. That path has rules the plain object path does not: the
		// controller validates additionalPodMetadata before it does anything else and rejects the
		// whole claim on a bad key, so an unqualified label takes every new sandbox down, not just
		// that label. Check it here, where -check-config can see it.
		claimsPod := false
		domains := []string{LabelDomainDefault}
		if b, ok := backendByName[id.Backend]; ok && b.Provision == ProvisionClaims {
			claimsPod = true
			domains = b.Provider.labelDomains()
		}
		for _, key := range sortedKeys(id.Labels) {
			var err error
			if claimsPod {
				err = validateClaimPodLabel(key, id.Labels[key], domains)
			} else {
				err = validateIdentityLabel(key, id.Labels[key])
			}
			if err != nil {
				fail("%s (%s): labels: %v", where, fp, err)
			}
		}
		for _, key := range sortedKeys(id.Annotations) {
			if err := validatePodAnnotation(key); err != nil {
				fail("%s (%s): annotations: %v", where, fp, err)
			}
		}
	}
	// retired_identities is the explicit bridge that distinguishes "this deployment's removed identity"
	// from "another deployment's identity" in a shared namespace. Only fingerprints are accepted: a
	// spec.name is the label the deployment that WROTE a row gave its identity, and a neighbour sharing
	// the namespace may have used the same name for a different key, so a name match would reclaim a
	// neighbour's row and release its instance. Fail closed on overlap with the active set so a config
	// edit cannot turn a live identity's lease into reclaim target.
	if len(c.Lease.RetiredIdentities) > 0 {
		activeFP := make(map[string]bool, len(c.Identities))
		for _, id := range c.Identities {
			if norm, err := NormalizeFingerprint(id.Fingerprint); err == nil {
				activeFP[norm] = true
			}
		}
		seenRetired := make(map[string]bool, len(c.Lease.RetiredIdentities))
		for i, raw := range c.Lease.RetiredIdentities {
			entry := strings.TrimSpace(raw)
			if entry == "" {
				fail("lease.retired_identities[%d]: entry must not be empty", i)
				continue
			}
			norm, err := NormalizeFingerprint(entry)
			if err != nil {
				fail("lease.retired_identities[%d]: %q is not a SHA256 fingerprint (%v); identity names are not accepted because a spec.name is not unique in a namespace shared with another byre deployment -- list the fingerprint instead", i, entry, err)
				continue
			}
			if activeFP[norm] {
				fail("lease.retired_identities[%d] %q also matches an active identity fingerprint", i, entry)
			}
			key := "fp:" + norm
			if seenRetired[key] {
				fail("lease.retired_identities[%d] %q is a duplicate entry", i, entry)
			}
			seenRetired[key] = true
		}
	}
	if len(c.Identities) == 0 {
		fail("at least one identity is required")
	}

	return errors.Join(errs...)
}

// Warnings lists conditions that are legal but wrong for a deployment. They are not errors because
// ADR-0006 keeps an ephemeral host key available for tests; -check-config prints them so an operator
// does not discover the choice from a client that refuses to connect after a restart.
func (c *Config) Warnings() []string {
	var out []string
	if strings.TrimSpace(c.HostKey) == "" {
		out = append(out, "host_key is empty: the gateway will generate an ephemeral host key, so its "+
			"fingerprint changes on every restart and clients cannot pin it (ADR-0006 allows this for tests only)")
	}
	return out
}

// checkHostKeyPath answers one question: can this path hold a persisted key?
//
// Three cases, mirroring what the front end does at startup — an existing file is used as is, a missing
// file is generated on first start (so the nearest existing ancestor must be writable), and anything
// else (a directory, an unreadable file) is a configuration error.
func checkHostKeyPath(path string) error {
	switch fi, err := os.Stat(path); {
	case err == nil:
		if fi.IsDir() {
			return fmt.Errorf("%s is a directory, not a key file", path)
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("cannot stat %s: %w", path, err)
	}

	// The file does not exist yet: it is created on first start, so the deepest existing ancestor has
	// to be writable. Probing with a temp file is deliberate — permission bits lie under ACLs, read-only
	// mounts and root squashing, and this is the failure ADR-0006 records from a real install.
	dir := filepath.Dir(path)
	for {
		fi, err := os.Stat(dir)
		if err == nil {
			if !fi.IsDir() {
				return fmt.Errorf("%s exists and is not a directory, so %s cannot be created", dir, path)
			}
			f, err := os.CreateTemp(dir, ".byre-hostkey-check-*")
			if err != nil {
				return fmt.Errorf("%s does not exist and %s is not writable (%v); a first start could "+
					"not persist a generated key", path, dir, err)
			}
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot stat %s: %w", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Errorf("no existing ancestor for %s", path)
		}
		dir = parent
	}
}

// LoadHostKeyCert reads certPath and returns the OpenSSH host certificate it holds. The file must
// exist and parse as an authorized_keys line, and the certificate must be a host certificate: a user
// certificate presented as a host identity is a misconfiguration, not a key to trust. Whether the
// certified key is the gateway's own host key is the caller's question (Validate and sshfront.New
// both ask it against the key they actually use).
func LoadHostKeyCert(certPath string) (*ssh.Certificate, error) {
	b, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("read certificate %s: %w", certPath, err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		return nil, fmt.Errorf("parse certificate %s: %w (want an OpenSSH certificate file, e.g. id_ed25519-cert.pub)", certPath, err)
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return nil, fmt.Errorf("%s is a plain public key, not a certificate (sign the host key: ssh-keygen -s <ca> -I byre-gateway -h -n <hostname> id_ed25519.pub)", certPath)
	}
	if cert.CertType != ssh.HostCert {
		return nil, fmt.Errorf("%s is a user certificate, not a host certificate (ssh-keygen -s needs -h)", certPath)
	}
	return cert, nil
}

// checkHostKeyCert answers one question: does certPath certify exactly the key at hostKeyPath?
//
// The host key must already exist. A certificate certifies a specific public key, and a key that has
// not been generated yet cannot be the one it certifies: the gateway would create a fresh key on
// first start and refuse the mismatch anyway, so -check-config says it before the rollout instead.
func checkHostKeyCert(hostKeyPath, certPath string) error {
	cert, err := LoadHostKeyCert(certPath)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(hostKeyPath)
	if err != nil {
		return fmt.Errorf("host_key %s cannot be read: %w (start the gateway once to generate the key, then sign its public key)", hostKeyPath, err)
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		return fmt.Errorf("parse host_key %s: %w", hostKeyPath, err)
	}
	if !bytes.Equal(cert.Key.Marshal(), signer.PublicKey().Marshal()) {
		return fmt.Errorf("certificate certifies %s but host_key is %s: sign the gateway's own host key public half",
			ssh.FingerprintSHA256(cert.Key), ssh.FingerprintSHA256(signer.PublicKey()))
	}
	return nil
}

// checkClaimLabel validates an identity name used inside a claim name. It is stricter than "any
// string" on purpose: the value ends up in a PVC name, and a name Kubernetes rejects produces a
// pod that never starts, hours after the config was written.
func checkClaimLabel(s string) error {
	if len(s) > 40 {
		return fmt.Errorf("%q is longer than 40 characters; it is embedded in a claim name", s)
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if !ok {
			return fmt.Errorf("%q contains %q; use lowercase letters, digits and '-' only", s, r)
		}
		if r == '-' && (i == 0 || i == len(s)-1) {
			return fmt.Errorf("%q must not start or end with '-'", s)
		}
	}
	return nil
}

// validateIdentityLabel checks an operator-declared label written onto leased objects. It is strict
// because a value Kubernetes rejects does not fail at config load: it fails on the first Acquire, hours
// later, as an annotate error that releases the instance it just created.
func validateIdentityLabel(key, value string) error {
	if key == "" {
		return errors.New("empty key")
	}
	if strings.HasPrefix(key, "byre.io/") || key == "app.kubernetes.io/managed-by" {
		return fmt.Errorf("%q is reserved: byre writes it", key)
	}
	if err := checkLabelName(key); err != nil {
		return err
	}
	if value == "" {
		return fmt.Errorf("%s: empty value", key)
	}
	if len(value) > 63 {
		return fmt.Errorf("%s: value %q is longer than 63 characters", key, value)
	}
	for i, r := range value {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !ok {
			return fmt.Errorf("%s: value %q contains %q; use letters, digits, '-', '_' and '.'", key, value, r)
		}
		if (r == '-' || r == '_' || r == '.') && (i == 0 || i == len(value)-1) {
			return fmt.Errorf("%s: value %q must start and end alphanumeric", key, value)
		}
	}
	return nil
}

// validateClaimPodLabel checks a label that reaches the pod through
// SandboxClaim.spec.additionalPodMetadata. That path is stricter than an ordinary object label, and the
// controller enforces it before it does anything else:
//
//	label "hermes.profile" must have a domain prefix (e.g. 'sandbox.users.io/my-label')
//	label domain "app.kubernetes.io" is not in the allowlist
//
// Either error rejects the whole claim with Ready=False, reason=InvalidMetadata, so the identity gets
// no sandbox at all. Validating here turns that outage into a failed -check-config at rollout time.
func validateClaimPodLabel(key, value string, domains []string) error {
	if err := validateIdentityLabel(key, value); err != nil {
		return err
	}
	domain, _, hasDomain := strings.Cut(key, "/")
	if !hasDomain {
		return fmt.Errorf("%q has no domain prefix: the sandbox controller rejects the whole claim "+
			"(Ready=False, reason=InvalidMetadata) and the identity gets no pod; use a key under %s, "+
			"for example %s/profile", key, LabelDomainDefault, LabelDomainDefault)
	}
	domain = strings.ToLower(domain)
	for _, d := range domains {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return nil
		}
	}
	return fmt.Errorf("%q: label domain %q is not in the sandbox controller's allowlist (%s), and it "+
		"rejects the whole claim rather than that one label; add the domain to agent-sandbox-config and "+
		"to provider.allowed_label_domains, or use a key under %s", key, domain,
		strings.Join(domains, ","), LabelDomainDefault)
}

// validatePodAnnotation checks a key destined for the pod's annotations. Annotations are not subject
// to the label-domain allowlist — upstream blocks only three system domains — which is exactly why an
// unqualified key like hermes.profile is legal here and illegal as a label.
func validatePodAnnotation(key string) error {
	if key == "" {
		return errors.New("empty key")
	}
	if strings.HasPrefix(key, "byre.io/") {
		return fmt.Errorf("%q is reserved: byre writes it", key)
	}
	if err := checkLabelName(key); err != nil {
		return err
	}
	domain, _, hasDomain := strings.Cut(key, "/")
	if !hasDomain {
		return nil
	}
	domain = strings.ToLower(domain)
	for _, restricted := range []string{"kubernetes.io", "k8s.io", "agents.x-k8s.io"} {
		if domain == restricted || strings.HasSuffix(domain, "."+restricted) {
			return fmt.Errorf("%q is in the restricted domain %q: the sandbox controller rejects the "+
				"whole claim (Ready=False, reason=InvalidMetadata)", key, domain)
		}
	}
	return nil
}

// checkLabelName accepts the DNS-subdomain form Kubernetes allows for a label key: an optional
// lowercase DNS prefix, a '/', then the name.
func checkLabelName(key string) error {
	name := key
	if i := strings.LastIndex(key, "/"); i >= 0 {
		prefix, rest := key[:i], key[i+1:]
		if prefix == "" || len(prefix) > 253 || rest == "" {
			return fmt.Errorf("key %q is not a valid label key", key)
		}
		for _, r := range prefix {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.') {
				return fmt.Errorf("key %q: prefix contains %q", key, r)
			}
		}
		name = rest
	}
	if name == "" || len(name) > 63 {
		return fmt.Errorf("key %q must have a name of 1-63 characters", key)
	}
	for i, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !ok {
			return fmt.Errorf("key %q contains %q", key, r)
		}
		if (r == '-' || r == '_' || r == '.') && (i == 0 || i == len(name)-1) {
			return fmt.Errorf("key %q must start and end alphanumeric", key)
		}
	}
	return nil
}

// validateVolumes checks the persistent-home block. Every field it needs is required there, because
// a missing storage class silently produces a claim that never binds and the symptom (a pod stuck
// Pending) points at the scheduler, not at the configuration.
func validateVolumes(where string, b Backend, fail func(string, ...any)) {
	v := b.Provider.Volumes
	if v == nil {
		return
	}
	if b.Provision != ProvisionWorkloads {
		fail("%s (%s): provider.volumes requires provision: %s; the %s path creates a claim API object "+
			"whose volumes are its own and cannot be pointed at an existing claim",
			where, b.Name, ProvisionWorkloads, b.Provision)
	}
	if strings.TrimSpace(v.MountPath) == "" {
		fail("%s (%s): provider.volumes.mount_path is required", where, b.Name)
	}
	if strings.TrimSpace(v.ClaimName) == "" {
		fail("%s (%s): provider.volumes.claim_name is required", where, b.Name)
	} else if !strings.Contains(v.ClaimName, "{{.Name}}") {
		// Without the placeholder every identity shares one claim, which is exactly the shared-disk
		// shape this feature exists to avoid.
		fail("%s (%s): provider.volumes.claim_name %q must contain {{.Name}}, otherwise every identity "+
			"would share one claim", where, b.Name, v.ClaimName)
	}
	if strings.TrimSpace(v.StorageClass) == "" {
		fail("%s (%s): provider.volumes.storage_class is required (there is no default: guessing one "+
			"ties a config file to one cluster)", where, b.Name)
	}
	if strings.TrimSpace(v.Size) == "" {
		fail("%s (%s): provider.volumes.size is required, e.g. 10Gi", where, b.Name)
	}
	if m := v.AccessMode; m != "" && m != "ReadWriteOnce" &&
		m != "ReadOnlyMany" && m != "ReadWriteMany" {
		fail("%s (%s): provider.volumes.access_mode %q is not a valid access mode", where, b.Name, m)
	}
}

// validateInstanceResources checks the shape, not the values. Whether "500m" parses is the driver's question
// -- it holds the quantity parser and this package deliberately does not import it (ADR-0007). Asking in both
// places would produce two different messages for one typo.
//
// What is checked here is the mistake that would be a mistake in any unit: a `resources:` block that
// configures nothing. Left alone it reads as "I set resources" while the driver keeps its defaults.
func validateInstanceResources(where string, b Backend, fail func(string, ...any)) {
	r := b.Provider.Resources
	if r == nil {
		return
	}
	if r.Requests.IsZero() && r.Limits.IsZero() {
		fail("%s (%s): provider.resources is set but has no cpu or memory; remove the block to keep the "+
			"defaults, or give values", where, b.Name)
	}
	for _, side := range []struct {
		name string
		size *ResourceSize
	}{{"requests", r.Requests}, {"limits", r.Limits}} {
		if side.size == nil {
			continue
		}
		for _, f := range []struct{ field, value string }{
			{"cpu", side.size.CPU}, {"memory", side.size.Memory},
		} {
			if f.value != "" && strings.TrimSpace(f.value) != f.value {
				fail("%s (%s): provider.resources.%s.%s %q has surrounding whitespace",
					where, b.Name, side.name, f.field, f.value)
			}
		}
	}
}

// sortedKeys keeps validation messages in a stable order; map iteration would make the same broken
// config produce a different message on every run.
func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func validateProvision(where string, b Backend, fail func(string, ...any)) {
	// An explicit zero is a configuration mistake, not a request for a default: both timeouts are
	// "how long to wait", and waiting for nothing fails every acquisition.
	if b.Provider.ReadyTimeout.IsSet() && b.Provider.ReadyTimeout.Std() <= 0 {
		fail("%s (%s): provider.ready_timeout must be > 0", where, b.Name)
	}
	if b.Command.Timeout.IsSet() && b.Command.Timeout.Std() <= 0 {
		fail("%s (%s): command.timeout must be > 0", where, b.Name)
	}
	switch b.Provision {
	case ProvisionClaims:
		if strings.TrimSpace(b.Namespace) == "" {
			fail("%s (%s): namespace is required for provision %s", where, b.Name, b.Provision)
		}
		// Claim APIs differ: some instantiate a named template, some only claim from a warm pool.
		if strings.TrimSpace(b.Provider.Template) == "" && strings.TrimSpace(b.Provider.WarmPool) == "" {
			fail("%s (%s): provider.template or provider.warm_pool is required for provision %s", where, b.Name, b.Provision)
		}
		if strings.TrimSpace(b.Provider.APIGroup) == "" ||
			strings.TrimSpace(b.Provider.APIVersion) == "" ||
			strings.TrimSpace(b.Provider.Resource) == "" ||
			strings.TrimSpace(b.Provider.ObjectKind) == "" {
			fail("%s (%s): provider.api_group, api_version, resource and object_kind are required for provision %s (no API is built in)",
				where, b.Name, b.Provision)
		}
	case ProvisionWorkloads:
		if strings.TrimSpace(b.Namespace) == "" {
			fail("%s (%s): namespace is required for provision %s", where, b.Name, b.Provision)
		}
		if strings.TrimSpace(b.Provider.Image) == "" {
			fail("%s (%s): provider.image is required for provision %s", where, b.Name, b.Provision)
		}
		validateInstanceResources(where, b, fail)
	case ProvisionEndpoints:
		if len(b.Endpoints) == 0 {
			fail("%s (%s): endpoints are required for provision %s", where, b.Name, b.Provision)
		}
		for _, ep := range b.Endpoints {
			host, port, err := net.SplitHostPort(ep)
			if err != nil || host == "" || port == "" {
				fail("%s (%s): endpoint %q must be host:port", where, b.Name, ep)
			}
		}
	case ProvisionCommand:
		if len(b.Command.Acquire) == 0 {
			fail("%s (%s): command.acquire is required for provision %s", where, b.Name, b.Provision)
		}
		// A backend without list is legal: it simply cannot be adopted after a restart.
	case "":
		fail("%s (%s): provision is required (%s|%s|%s|%s)",
			where, b.Name, ProvisionClaims, ProvisionWorkloads, ProvisionEndpoints, ProvisionCommand)
	default:
		fail("%s (%s): unknown provision %q (want %s|%s|%s|%s)", where, b.Name, b.Provision,
			ProvisionClaims, ProvisionWorkloads, ProvisionEndpoints, ProvisionCommand)
	}
}

// NormalizeFingerprint canonicalises an SSH public-key fingerprint.
//
// Accepted inputs: "SHA256:AbC...=" and the bare "AbC...=" body; the returned form is always the bare
// unpadded base64 body, so two spellings of the same key never become two identities.
//
// The decoded length is checked, not just the base64 alphabet: sha256 fingerprints are 32 bytes, and a
// truncated one decodes happily into a shorter string that can never match a real client key. That
// failure is silent — the gateway starts, accepts nobody, and -check-config said the file was fine.
func NormalizeFingerprint(s string) (string, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return "", errors.New("fingerprint is empty")
	}
	if strings.HasPrefix(raw, "SHA256:") {
		raw = raw[len("SHA256:"):]
	}
	raw = strings.TrimRight(raw, "=")
	if raw == "" {
		return "", fmt.Errorf("fingerprint %q has no body", s)
	}
	sum, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("fingerprint %q is not base64: %w", s, err)
	}
	if len(sum) != sha256.Size {
		return "", fmt.Errorf("fingerprint %q decodes to %d bytes, want %d (a SHA256 fingerprint)",
			s, len(sum), sha256.Size)
	}
	return raw, nil
}
