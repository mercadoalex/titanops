// Command titanops-mcp is a read-only MCP server (stdio) for the TitanOps gateway.
//
// Every tool calls the gateway /v1 API over HTTPS (or HTTP on a loopback address) with a
// bearer token of the viewer role. No tool changes the platform. Results are JSON
// envelopes that name the fields holding text from monitored systems as untrusted.
//
// stdout carries only the MCP protocol. Every log line goes to stderr and never contains
// the token. The SDK also supports streamable HTTP. It is deliberately not enabled: a
// network transport would need its own authentication, and that is out of scope here.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/client"
	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/config"
	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/sanitize"
	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("titanops-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")
	check := fs.Bool("check", false, "call GET /v1/info once with the token, print OK or the error kind to stderr, and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "titanops-mcp takes no arguments. The token is never accepted as a flag. See the environment variables in docs/mcp-server.md.")
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, "titanops-mcp", version)
		return 0
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "titanops-mcp: configuration error:", err)
		return 1
	}
	redactor := sanitize.NewRedactor(cfg.Token.Reveal())
	log := newLogger(stderr, redactor)

	tlsCfg, err := cfg.TLSConfig()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "titanops-mcp: configuration error:", err)
		return 1
	}
	tr := newTransport(tlsCfg)

	gw, err := client.New(client.Options{
		BaseURL: cfg.BaseURL, Token: cfg.Token.Reveal(), UserAgent: "titanops-mcp/" + version,
		Timeout: cfg.Timeout, MaxResponseBytes: cfg.MaxResponseBytes, MaxRetries: cfg.MaxRetries, Transport: tr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "titanops-mcp: configuration error:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *check {
		return runCheck(ctx, gw, stderr)
	}

	srv, err := server.New(server.Options{
		Gateway: gw, Version: version, MaxPages: cfg.MaxPages, CallTimeout: cfg.CallTimeout, Token: cfg.Token.Reveal(), Logger: log,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "titanops-mcp:", err)
		return 1
	}
	log.Info("starting", "version", version, "config", cfg)
	if err := srv.Run(ctx, &mcp.IOTransport{Reader: nopCloser{stdin}, Writer: nopWriteCloser{stdout}, MaxLineLength: 1 << 20}); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		log.Error("server stopped", "error", redactor.Apply(err.Error()))
		return 1
	}
	return 0
}

// runCheck does one GET /v1/info and reports the outcome on stderr.
func runCheck(ctx context.Context, gw *client.Client, stderr io.Writer) int {
	if _, _, err := gw.GetInfo(ctx); err != nil {
		kind := client.KindUpstreamError
		var ae *client.APIError
		if errors.As(err, &ae) {
			kind = ae.Kind
		}
		_, _ = fmt.Fprintln(stderr, "titanops-mcp: check failed:", kind)
		return 1
	}
	_, _ = fmt.Fprintln(stderr, "OK")
	return 0
}

// newLogger writes to stderr. A redacting ReplaceAttr removes the token from every string.
func newLogger(w io.Writer, r *sanitize.Redactor) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() == slog.KindString {
				a.Value = slog.StringValue(r.Apply(a.Value.String()))
			}
			return a
		},
	}))
}

type nopCloser struct{ io.Reader }

func (nopCloser) Close() error { return nil }

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// newTransport returns the transport for gateway requests. The gateway is reached directly:
// HTTP_PROXY and HTTPS_PROXY in the environment must not route the bearer token through
// another host.
func newTransport(tlsCfg *tls.Config) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	tr.Proxy = nil
	return tr
}
