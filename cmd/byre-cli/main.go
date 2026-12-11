// Command byre-cli runs one command in a byre lease.
//
// It is a thin SSH client, not a job runner. It opens one connection to the gateway, is handed a lease,
// runs the command on the leased instance, streams stdout and stderr back unchanged, and exits with the
// command's own exit status.
//
// The one thing it does that a bare `ssh` cannot: tell "the command exited 255" apart from "the
// connection failed". OpenSSH uses 255 for its own errors, so `ssh gateway -- make` returning 255 is
// ambiguous; here 255 is always the command's status and byre-cli's own failures use 125.
//
// Deliberately absent: queues, concurrency limits, retries, ttl negotiation, background jobs, and any
// client-side state. A command that finishes leaves nothing behind. See docs/byre-exec.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// Exit codes byre-cli itself uses. The command's own status is never rewritten: it is forwarded as it
// came, 255 included.
const (
	exitUsage   = 2   // the invocation was wrong (bad flag, no command, unusable config)
	exitByreErr = 125 // byre-cli could not start or finish the SSH session
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run is separated from main so the exit-code contract is testable without exec'ing the binary.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		usage(stdout)
		return exitUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "exec":
		return runExec(args[1:], stdin, stdout, stderr, getenv)
	default:
		fmt.Fprintf(stderr, "byre-cli: unknown command %q\n\n", args[0])
		usage(stderr)
		return exitUsage
	}
}

func runExec(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("byre-cli exec", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { usage(stderr) }

	var f flags
	// Both spellings bind to the same variable; usage() documents the short ones.
	for _, name := range []string{"gateway", "g"} {
		fs.StringVar(&f.gateway, name, "", "gateway host or IP")
	}
	for _, name := range []string{"port", "p"} {
		fs.IntVar(&f.port, name, 0, "gateway SSH port")
	}
	for _, name := range []string{"key", "i"} {
		fs.StringVar(&f.key, name, "", "client private key")
	}
	for _, name := range []string{"user", "u"} {
		fs.StringVar(&f.user, name, "", "SSH username")
	}
	fs.StringVar(&f.knownHosts, "known-hosts", "", "known_hosts file")
	fs.BoolVar(&f.insecure, "insecure", false, "skip host key verification")
	fs.StringVar(&f.config, "config", "", "config file")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage(stdout)
			return 0
		}
		return exitUsage
	}
	set := map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })

	command := fs.Args()
	if len(command) == 0 {
		fmt.Fprintf(stderr, "byre-cli: nothing to run: pass -- <command> [args...]\n\n")
		usage(stderr)
		return exitUsage
	}

	cfg, err := resolve(f, set, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "byre-cli: %v\n", err)
		return exitUsage
	}
	return execInLease(cfg, command, stdin, stdout, stderr)
}

func usage(w io.Writer) {
	fmt.Fprint(w, `byre-cli — run one command in a byre lease

USAGE
  byre-cli exec [flags] -- <command> [args...]

byre-cli is a thin SSH client for a byre gateway: one connection, one lease, one command. The
command's stdout and stderr come back unchanged and its exit status is forwarded verbatim. stdin is
forwarded too, so "cat file | byre-cli exec -- sha256sum" works.

It is a wrapper around SSH, not a job queue. There is no queue, no concurrency limit, no retry, no
ttl negotiation and no background mode; nothing about a finished command is recorded anywhere. If you
need ControlMaster reuse, an interactive shell, or port forwarding, use ssh directly instead.

EXIT STATUS
  0-255  the command's own exit status, forwarded verbatim. 255 means the command exited 255 — it is
         not byre-cli's error, which is the distinction ssh cannot make.
  125    byre-cli could not run the command: unusable key, dial/auth/handshake failure, or the
         connection closed before the command reported a status.
  2      bad usage: unknown flag, no command, or unusable configuration.

FLAGS
  -g, --gateway HOST     gateway host or IP        (env BYRE_GATEWAY, config gateway)
  -p, --port N           gateway SSH port          (default 2222; env BYRE_PORT, config port)
  -i, --key PATH         client private key        (default ~/.ssh/id_ed25519; env BYRE_KEY, config key)
  -u, --user NAME        SSH username              (default sandbox; env BYRE_USER, config user)
      --known-hosts PATH known_hosts file          (default ~/.ssh/known_hosts)
      --insecure         accept any host key       (local quickstarts only)
      --config PATH      config file               (default ~/.config/byre/config.toml)
  -h, --help

CONFIG FILE
  ~/.config/byre/config.toml holds four values; flags win over environment variables, which win over
  the file:

    gateway = "127.0.0.1"
    port    = 2222
    key     = "~/.ssh/byre_client"
    user    = "sandbox"

  The gateway does not check the SSH username: it authorises by public key, so any name works. Keep
  the default unless something else is meaningful to you.
`)
}
