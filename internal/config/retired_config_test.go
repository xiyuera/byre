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
	c.Lease.RetiredIdentities = []string{retiredBare, "old-agent"}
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
	if err := yaml.Unmarshal([]byte("lease:\n  retired_identities: [old-agent]\n  retired_grace: 0s\n"), &doc); err != nil {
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
		{"overlap identity name", NewDuration(time.Minute), []string{"active-agent"}},
		{"negative grace", NewDuration(-time.Second), []string{"old-agent"}},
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
