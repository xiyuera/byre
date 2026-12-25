package config

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func secondFP() string {
	sum := sha256.Sum256([]byte("retired identity"))
	return "SHA256:" + base64.StdEncoding.EncodeToString(sum[:])
}

func TestRetiredIdentitiesDefaultsAndExplicitZeroGrace(t *testing.T) {
	c := baseConfig(t)
	c.Identities = []Identity{{Fingerprint: goodFP, Name: "active-agent", Backend: "claims"}}
	retiredBare := strings.TrimPrefix(secondFP(), "SHA256:")
	c.Lease.RetiredIdentities = []string{retiredBare}
	c.ApplyDefaults()

	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := c.Lease.RetiredGrace.Std(); got != DefaultRetiredGrace {
		t.Fatalf("default retired_grace = %s, want %s", got, DefaultRetiredGrace)
	}

	var doc struct {
		Lease Lease `yaml:"lease"`
	}
	if err := yaml.Unmarshal([]byte("lease:\n  retired_identities: [\""+retiredBare+"\"]\n  retired_grace: 0s\n"), &doc); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	c2 := baseConfig(t)
	c2.Identities = []Identity{{Fingerprint: goodFP, Name: "active-agent", Backend: "claims"}}
	c2.Lease.RetiredIdentities = doc.Lease.RetiredIdentities
	c2.Lease.RetiredGrace = doc.Lease.RetiredGrace
	c2.ApplyDefaults()
	if err := c2.Validate(); err != nil {
		t.Fatalf("Validate explicit zero grace: %v", err)
	}
	if got := c2.Lease.RetiredGrace.Std(); got != 0 {
		t.Fatalf("explicit retired_grace 0s became %s, want 0s", got)
	}
}

func TestRetiredIdentitiesRejectOverlapAndMalformedEntries(t *testing.T) {
	cases := []struct {
		name  string
		grace Duration
		ids   []string
	}{
		{"overlap fingerprint without prefix", NewDuration(time.Minute), []string{strings.TrimPrefix(goodFP, "SHA256:")}},
		{"overlap fingerprint with prefix", NewDuration(time.Minute), []string{goodFP}},
		{"negative grace", NewDuration(-time.Second), []string{strings.TrimPrefix(secondFP(), "SHA256:")}},
		{"empty entry", NewDuration(time.Minute), []string{"  "}},
		{"malformed name", NewDuration(time.Minute), []string{"Not_A_Name!"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := baseConfig(t)
			c.Identities = []Identity{{Fingerprint: goodFP, Name: "active-agent", Backend: "claims"}}
			c.Lease.RetiredIdentities = tc.ids
			c.Lease.RetiredGrace = tc.grace
			c.ApplyDefaults()
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate accepted %s", tc.name)
			}
			if !strings.Contains(err.Error(), "retired_") {
				t.Fatalf("error should mention retired config key, got: %v", err)
			}
		})
	}
}

// A spec.name is a label the deployment that wrote a row chose, and a neighbour sharing the namespace
// may have given a different key the same name; a retired entry that is a name would therefore match
// a foreign row. Only fingerprints are accepted, and the rejection says so.
func TestRetiredIdentitiesRejectNameEntries(t *testing.T) {
	for _, name := range []string{"old-agent", "active-agent"} {
		c := baseConfig(t)
		c.Identities = []Identity{{Fingerprint: goodFP, Name: "active-agent", Backend: "claims"}}
		c.Lease.RetiredIdentities = []string{name}
		c.ApplyDefaults()
		err := c.Validate()
		if err == nil {
			t.Fatalf("Validate accepted retired identity name %q", name)
		}
		msg := err.Error()
		for _, want := range []string{"lease.retired_identities[0]", "not a SHA256 fingerprint", "not unique"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("error for %q should say %q, got: %v", name, want, err)
			}
		}
	}
}
