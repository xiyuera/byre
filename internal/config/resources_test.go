package config

import (
	"strings"
	"testing"
)

// The shape check lives in config and the value check in the driver (ADR-0007: this package holds no
// Kubernetes types). That split is only sound if the shape check catches the mistake that would otherwise pass
// silently -- a `resources:` block that configures nothing, which reads as "sized" while the driver keeps its
// defaults.

// workloadsBackend turns the first backend of a base config into a `workloads` one, which is the only kind that
// reads provider.resources.
func workloadsBackend(t *testing.T) *Config {
	t.Helper()
	c := baseConfig(t)
	b := &c.Backends[0]
	b.Provision = ProvisionWorkloads
	b.Provider.Image = "registry.example/sshd:1"
	return c
}

func TestEmptyResourcesBlockIsRejected(t *testing.T) {
	c := workloadsBackend(t)
	c.Backends[0].Provider.Resources = &InstanceResources{}

	err := c.Validate()
	if err == nil {
		t.Fatal("an empty provider.resources block was accepted")
	}
	if !strings.Contains(err.Error(), "resources") || !strings.Contains(err.Error(), "cpu or memory") {
		t.Fatalf("error does not explain what is missing: %v", err)
	}
}

func TestResourcesOnAClaimsBackendIsIgnored(t *testing.T) {
	// `claims` hands the pod description to a controller, so these fields are not this driver's business. The
	// validator does not run for that kind, deliberately: a shared config file may carry both, and failing a
	// claims backend for a field it never reads would be a worse rule than ignoring it.
	c := baseConfig(t)
	c.Backends[0].Provider.Resources = &InstanceResources{}

	if err := c.Validate(); err != nil {
		t.Fatalf("claims backend rejected for a field it does not read: %v", err)
	}
}

func TestResourcesWithWhitespaceIsRejected(t *testing.T) {
	c := workloadsBackend(t)
	c.Backends[0].Provider.Resources = &InstanceResources{
		Limits: &ResourceSize{Memory: " 512Mi"},
	}

	err := c.Validate()
	if err == nil {
		t.Fatal(`" 512Mi" was accepted; the driver would trim it, so the file would not say what it means`)
	}
	if !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("error does not name the problem: %v", err)
	}
}

func TestResourcesWithAValuePassesShapeCheck(t *testing.T) {
	// The value itself is the driver's question. This asserts the shape check does not double-check it: "half a
	// core" is accepted here and rejected by the driver, which keeps one message per typo.
	c := workloadsBackend(t)
	c.Backends[0].Provider.Resources = &InstanceResources{
		Requests: &ResourceSize{CPU: "half a core"},
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		t.Fatalf("shape check should not reject a value the driver owns: %v", err)
	}
}
