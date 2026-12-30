package agentchannel

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/shared/titanops-agentchannel/client"
)

// fakeProxy is an HTTP CONNECT proxy that tunnels every request to target and counts them.
func fakeProxy(t *testing.T, target string) (addr string, connects *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	connects = new(atomic.Int32)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil || !strings.HasPrefix(line, "CONNECT ") {
					return
				}
				for { // skip the request headers
					h, err := br.ReadString('\n')
					if err != nil || h == "\r\n" {
						break
					}
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				connects.Add(1)
				io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	return l.Addr().String(), connects
}

// The reference client follows the proxy environment by default and goes straight to the core
// when DisableProxy is set. The address is a name, not a loopback IP, because the proxy
// variables are never applied to loopback addresses. Go reads the proxy variables once per
// process, so each client runs in a child process (this test binary, TestProxyChild) that
// starts with the variables set.
func TestReferenceClientProxyBehavior(t *testing.T) {
	e := newEnv(t, nil)
	_, port, err := net.SplitHostPort(e.addr)
	if err != nil {
		t.Fatal(err)
	}
	proxy, connects := fakeProxy(t, e.addr)

	run := func(disable bool) error {
		cfg := e.writeAgent(t.TempDir(), "titanops", "earthworm-agent")
		cmd := exec.Command(os.Args[0], "-test.run=^TestProxyChild$", "-test.count=1")
		cmd.Env = append(os.Environ(),
			"HTTPS_PROXY=http://"+proxy, "https_proxy=http://"+proxy,
			"ALL_PROXY=http://"+proxy, "all_proxy=http://"+proxy,
			"NO_PROXY=", "no_proxy=",
			"PROXY_CHILD_ADDR="+net.JoinHostPort("ingest.test", port),
			"PROXY_CHILD_CERT="+cfg.CertFile, "PROXY_CHILD_KEY="+cfg.KeyFile, "PROXY_CHILD_CA="+cfg.CAFile,
			"PROXY_CHILD_DISABLE="+strconv.FormatBool(disable),
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("child (DisableProxy=%v): %s", disable, out)
		}
		return err
	}

	if err := run(false); err != nil {
		t.Fatalf("default: %v", err)
	}
	if n := connects.Load(); n != 1 {
		t.Fatalf("default behavior: %d connections through the proxy, want 1", n)
	}
	// "ingest.test" does not resolve, so a direct connection fails. What matters is that the
	// proxy is not used.
	_ = run(true)
	if n := connects.Load(); n != 1 {
		t.Fatalf("DisableProxy: %d connections through the proxy, want still 1", n)
	}
}

// TestProxyChild is the client side of TestReferenceClientProxyBehavior. It does nothing in a
// normal test run.
func TestProxyChild(t *testing.T) {
	addr := os.Getenv("PROXY_CHILD_ADDR")
	if addr == "" {
		t.Skip("only runs as a child of TestReferenceClientProxyBehavior")
	}
	c, err := client.Dial(client.Config{
		Address: addr, ServerName: "ingest.test",
		CertFile: os.Getenv("PROXY_CHILD_CERT"), KeyFile: os.Getenv("PROXY_CHILD_KEY"), CAFile: os.Getenv("PROXY_CHILD_CA"),
		DisableProxy: os.Getenv("PROXY_CHILD_DISABLE") == "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := c.Send(ctx, goodEvent())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Accepted {
		t.Fatalf("rejected: %+v", res)
	}
}
