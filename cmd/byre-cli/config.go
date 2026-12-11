package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// settings is everything one exec needs. Four values come from flags, environment or the config file;
// the rest are defaults.
type settings struct {
	Gateway    string
	Port       int
	Key        string // expanded: no leading ~
	User       string
	KnownHosts string // expanded
	Insecure   bool
}

// flags holds raw flag values. Zero values mean "not given": resolve decides by its `given` set, not by
// comparing against a default, so `--port 0` is distinguishable from "no --port" and then rejected.
type flags struct {
	gateway    string
	port       int
	key        string
	user       string
	knownHosts string
	insecure   bool
	config     string
}

const (
	defaultPort = 2222
	// The gateway authenticates by public key and ignores the SSH username (see
	// internal/sshfront/server.go, which drops ssh.ConnMetadata in PublicKeyCallback). Any value works;
	// "sandbox" is what the documentation uses, so it is the default here.
	defaultUser = "sandbox"
	defaultKey  = "~/.ssh/id_ed25519"
)

func resolve(f flags, given map[string]bool, getenv func(string) string) (settings, error) {
	fc, err := loadFileConfig(f.config, getenv)
	if err != nil {
		return settings{}, err
	}

	explicit := func(names ...string) bool {
		for _, n := range names {
			if given[n] {
				return true
			}
		}
		return false
	}

	out := settings{
		Port:     defaultPort,
		User:     defaultUser,
		Insecure: f.insecure,
	}

	// Precedence is flag > environment > file > default. Each branch is written out instead of being
	// folded into a helper: with four values, a wrong order is the likeliest bug here.
	switch {
	case explicit("gateway", "g"):
		out.Gateway = f.gateway
	case getenv("BYRE_GATEWAY") != "":
		out.Gateway = getenv("BYRE_GATEWAY")
	default:
		out.Gateway = fc.Gateway
	}

	switch {
	case explicit("port", "p"):
		out.Port = f.port
	case getenv("BYRE_PORT") != "":
		n, err := strconv.Atoi(strings.TrimSpace(getenv("BYRE_PORT")))
		if err != nil {
			return settings{}, fmt.Errorf("BYRE_PORT=%q is not a number", getenv("BYRE_PORT"))
		}
		out.Port = n
	case fc.Port != nil:
		out.Port = *fc.Port
	}

	switch {
	case explicit("key", "i"):
		out.Key = f.key
	case getenv("BYRE_KEY") != "":
		out.Key = getenv("BYRE_KEY")
	case fc.Key != "":
		out.Key = fc.Key
	default:
		out.Key = defaultKey
	}

	switch {
	case explicit("user", "u"):
		out.User = f.user
	case getenv("BYRE_USER") != "":
		out.User = getenv("BYRE_USER")
	case fc.User != "":
		out.User = fc.User
	}

	out.KnownHosts = f.knownHosts
	if out.KnownHosts == "" {
		out.KnownHosts = "~/.ssh/known_hosts"
	}

	var err2 error
	if out.Gateway, err2 = expandHome(strings.TrimSpace(out.Gateway)); err2 != nil {
		return settings{}, err2
	}
	if out.Key, err2 = expandHome(out.Key); err2 != nil {
		return settings{}, err2
	}
	if out.KnownHosts, err2 = expandHome(out.KnownHosts); err2 != nil {
		return settings{}, err2
	}

	if out.Gateway == "" {
		return settings{}, errors.New("no gateway: pass --gateway, set BYRE_GATEWAY, " +
			"or write `gateway = \"host\"` in ~/.config/byre/config.toml")
	}
	if out.Port < 1 || out.Port > 65535 {
		return settings{}, fmt.Errorf("port %d out of range 1-65535", out.Port)
	}
	return out, nil
}

// fileConfig is the optional ~/.config/byre/config.toml. Port is a pointer so "absent" and "0" differ.
type fileConfig struct {
	Gateway string
	Port    *int
	Key     string
	User    string
}

// loadFileConfig reads the config file. A missing file at the default path is normal and means "no
// file"; a missing file named by --config is an error, because the user asked for that file.
func loadFileConfig(path string, getenv func(string) string) (fileConfig, error) {
	explicit := path != ""
	if path == "" {
		dir := ""
		if xdg := getenv("XDG_CONFIG_HOME"); xdg != "" {
			dir = xdg
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".config")
		}
		if dir != "" {
			path = filepath.Join(dir, "byre", "config.toml")
		}
	}
	if path == "" {
		return fileConfig{}, nil
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		fc, err := parseConfig(data)
		if err != nil {
			return fileConfig{}, fmt.Errorf("%s: %w", path, err)
		}
		return fc, nil
	case errors.Is(err, os.ErrNotExist) && !explicit:
		return fileConfig{}, nil
	default:
		return fileConfig{}, fmt.Errorf("read config: %w", err)
	}
}

// parseConfig understands the four keys this program has, and nothing else: no tables, no arrays, no
// multi-line strings. A misspelled key is an error rather than a silent default, because a typo in
// `gateway` would otherwise surface as "the connection went to the wrong place".
func parseConfig(data []byte) (fileConfig, error) {
	var fc fileConfig
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return fc, fmt.Errorf("line %d: want `key = value`, got %q", i+1, line)
		}
		key = strings.TrimSpace(key)
		val = unquote(stripComment(strings.TrimSpace(val)))
		switch key {
		case "gateway":
			fc.Gateway = val
		case "port":
			n, err := strconv.Atoi(val)
			if err != nil {
				return fc, fmt.Errorf("line %d: port %q is not a number", i+1, val)
			}
			fc.Port = &n
		case "key":
			fc.Key = val
		case "user":
			fc.User = val
		default:
			return fc, fmt.Errorf("line %d: unknown key %q (want gateway, port, key, user)", i+1, key)
		}
	}
	return fc, nil
}

// stripComment drops a trailing `# comment`, and tolerates one after a quoted value. A quote inside the
// value is the value's own business: `gateway = "a#b"` keeps its `#`.
func stripComment(v string) string {
	if v == "" {
		return v
	}
	if v[0] == '"' || v[0] == '\'' {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[:end+2] // through the closing quote; anything after it is a comment
		}
		return v
	}
	if i := strings.IndexByte(v, '#'); i >= 0 {
		return strings.TrimSpace(v[:i])
	}
	return v
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %q: %w", p, err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}
