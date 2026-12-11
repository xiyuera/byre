package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// TestResolvePrecedence is the contract from the card, one layer at a time: flag beats environment,
// environment beats the file, the file beats the default.
func TestResolvePrecedence(t *testing.T) {
	cfgPath := writeTempFile(t, "config.toml", `
# the four values this program has, and nothing else
gateway = "file-gw"
port    = 2200
key     = "file-key"
user    = "file-user"
`)
	env := envFrom(map[string]string{
		"BYRE_GATEWAY": "env-gw",
		"BYRE_PORT":    "2201",
		"BYRE_KEY":     "env-key",
		"BYRE_USER":    "env-user",
	})

	t.Run("file only", func(t *testing.T) {
		got, err := resolve(flags{config: cfgPath}, map[string]bool{}, emptyEnv)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.Gateway != "file-gw" || got.Port != 2200 || got.Key != "file-key" || got.User != "file-user" {
			t.Fatalf("settings = %+v", got)
		}
	})

	t.Run("environment beats file", func(t *testing.T) {
		got, err := resolve(flags{config: cfgPath}, map[string]bool{}, env)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.Gateway != "env-gw" || got.Port != 2201 || got.Key != "env-key" || got.User != "env-user" {
			t.Fatalf("settings = %+v", got)
		}
	})

	t.Run("flags beat environment", func(t *testing.T) {
		f := flags{gateway: "flag-gw", port: 2202, key: "flag-key", user: "flag-user", config: cfgPath}
		given := map[string]bool{"gateway": true, "port": true, "key": true, "user": true}
		got, err := resolve(f, given, env)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.Gateway != "flag-gw" || got.Port != 2202 || got.Key != "flag-key" || got.User != "flag-user" {
			t.Fatalf("settings = %+v", got)
		}
	})

	t.Run("defaults", func(t *testing.T) {
		got, err := resolve(flags{gateway: "gw"}, map[string]bool{"gateway": true}, emptyEnv)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.Port != defaultPort {
			t.Errorf("port = %d, want %d", got.Port, defaultPort)
		}
		if got.User != defaultUser {
			t.Errorf("user = %q, want %q", got.User, defaultUser)
		}
		if !strings.HasSuffix(got.Key, filepath.Join(".ssh", "id_ed25519")) {
			t.Errorf("key = %q, want the ssh default identity", got.Key)
		}
	})
}

func TestResolveExpandsHome(t *testing.T) {
	got, err := resolve(flags{gateway: "gw", key: "~/keys/byre"}, map[string]bool{"gateway": true, "key": true}, emptyEnv)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	if want := filepath.Join(home, "keys", "byre"); got.Key != want {
		t.Fatalf("key = %q, want %q", got.Key, want)
	}
}

func TestResolveRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		f    flags
		give map[string]bool
		env  func(string) string
		want string
	}{
		{
			name: "no gateway anywhere",
			f:    flags{},
			give: map[string]bool{},
			env:  emptyEnv,
			want: "no gateway",
		},
		{
			name: "port out of range",
			f:    flags{gateway: "gw", port: 70000},
			give: map[string]bool{"gateway": true, "port": true},
			env:  emptyEnv,
			want: "out of range",
		},
		{
			name: "env port is not a number",
			f:    flags{gateway: "gw"},
			give: map[string]bool{"gateway": true},
			env:  envFrom(map[string]string{"BYRE_PORT": "twenty-two"}),
			want: "not a number",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolve(tc.f, tc.give, tc.env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestParseConfig(t *testing.T) {
	t.Run("four keys", func(t *testing.T) {
		fc, err := parseConfig([]byte("gateway = \"gw\"\nport = 2222\nkey = 'k'\nuser = agent\n"))
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}
		if fc.Gateway != "gw" || fc.Port == nil || *fc.Port != 2222 || fc.Key != "k" || fc.User != "agent" {
			t.Fatalf("fileConfig = %+v", fc)
		}
	})

	t.Run("comments and blanks", func(t *testing.T) {
		fc, err := parseConfig([]byte("# a comment\n\n  gateway = \"gw\"  # trailing\n"))
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}
		if fc.Gateway != "gw" {
			t.Fatalf("gateway = %q", fc.Gateway)
		}
	})

	t.Run("typo is an error", func(t *testing.T) {
		// A silently ignored `gatway` would send the connection somewhere else, which is the worst
		// failure mode a config file has.
		if _, err := parseConfig([]byte("gatway = \"gw\"\n")); err == nil {
			t.Fatal("unknown key accepted")
		}
	})

	t.Run("not a key/value line", func(t *testing.T) {
		if _, err := parseConfig([]byte("[section]\n")); err == nil {
			t.Fatal("table header accepted")
		}
	})

	t.Run("port must be a number", func(t *testing.T) {
		if _, err := parseConfig([]byte("port = 22x\n")); err == nil {
			t.Fatal("non-numeric port accepted")
		}
	})
}

func TestLoadFileConfig(t *testing.T) {
	t.Run("explicit missing file is an error", func(t *testing.T) {
		_, err := loadFileConfig(filepath.Join(t.TempDir(), "absent.toml"), emptyEnv)
		if err == nil {
			t.Fatal("missing --config file was accepted")
		}
	})
	t.Run("default missing file is empty config", func(t *testing.T) {
		fc, err := loadFileConfig("", envFrom(map[string]string{"XDG_CONFIG_HOME": t.TempDir()}))
		if err != nil {
			t.Fatalf("loadFileConfig: %v", err)
		}
		if fc.Gateway != "" || fc.Port != nil {
			t.Fatalf("fileConfig = %+v", fc)
		}
	})
}
