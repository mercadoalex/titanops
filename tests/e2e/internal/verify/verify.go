// Package verify is the checker that the kind end-to-end workflow runs inside the cluster
// (docs/e2e-kind.md). Each subcommand is one probe of the agent channel or the gateway and
// prints one line that a workflow step can grep:
//
//	E2E-PASS <scenario>[: detail]   exit code 0
//	E2E-FAIL <scenario>: <reason>   exit code 1 (2 for a usage error)
//
// Certificates, keys and tokens are read from files, which Kubernetes mounts from Secrets.
// Nothing here prints their content. The subcommands:
//
//	emit          send events over the agent channel as the identity of the given certificate
//	expect-reject check that the core refuses a connection, and say how (handshake or permission_denied)
//	incidents     poll GET /v1/incidents for the expected incident, or for none
//	tls-serial    print the serial of the core's server certificate, or wait until it changes
//	ready         poll GET /readyz
package verify

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Exit codes of Run.
const (
	ExitPass  = 0
	ExitFail  = 1
	ExitUsage = 2
)

// usageError marks a mistake in the command line, as opposed to a failed check.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{msg: fmt.Sprintf(format, a...)} }

// failure is a failed check: the scenario did not behave as the test expects.
type failure struct{ reason string }

func (e *failure) Error() string { return e.reason }

func failf(format string, a ...any) error { return &failure{reason: fmt.Sprintf(format, a...)} }

// Run executes one subcommand. args does not include the program name. It returns the exit
// code and writes the E2E-PASS or E2E-FAIL line to stdout.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: verifier <emit|expect-reject|incidents|tls-serial|ready> [flags]")
		fmt.Fprintln(stdout, "E2E-FAIL usage: missing subcommand")
		return ExitUsage
	}
	cmd, rest := args[0], args[1:]
	run, ok := map[string]func(context.Context, *flag.FlagSet, []string, io.Writer) (string, string, error){
		"emit":          emitCmd,
		"expect-reject": expectRejectCmd,
		"incidents":     incidentsCmd,
		"tls-serial":    tlsSerialCmd,
		"ready":         readyCmd,
	}[cmd]
	if !ok {
		fmt.Fprintf(stderr, "unknown subcommand %q\n", cmd)
		fmt.Fprintln(stdout, "E2E-FAIL usage: unknown subcommand")
		return ExitUsage
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	scenario, detail, err := run(ctx, fs, rest, stderr)
	if scenario == "" {
		scenario = cmd
	}
	var ue *usageError
	switch {
	case err == nil:
		if detail != "" {
			fmt.Fprintf(stdout, "E2E-PASS %s: %s\n", scenario, oneLine(detail))
		} else {
			fmt.Fprintf(stdout, "E2E-PASS %s\n", scenario)
		}
		return ExitPass
	case errors.Is(err, flag.ErrHelp):
		return ExitUsage
	case errors.As(err, &ue):
		fmt.Fprintf(stdout, "E2E-FAIL %s: usage: %s\n", scenario, oneLine(ue.msg))
		return ExitUsage
	default:
		fmt.Fprintf(stdout, "E2E-FAIL %s: %s\n", scenario, oneLine(err.Error()))
		return ExitFail
	}
}

// oneLine keeps a result on one line so that it can be grepped.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// scenarioFlag registers --scenario, the name printed in the result line.
func scenarioFlag(fs *flag.FlagSet) *string {
	return fs.String("scenario", fs.Name(), "name printed in the E2E-PASS and E2E-FAIL line")
}

// parse parses args. A bad flag is a usage error (the flag package has printed the detail).
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usagef("invalid flags")
	}
	if fs.NArg() > 0 {
		return usagef("unexpected argument %q", fs.Arg(0))
	}
	return nil
}

// sleep waits for d or until ctx ends. It reports whether the full time passed.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// readSecretFile reads a one-line secret (a token) and trims white space.
func readSecretFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", path, errors.Unwrap(err))
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return s, nil
}
