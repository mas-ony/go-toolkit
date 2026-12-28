package server

// Tests for serve.go: Serve waits for the requests in flight, up to the
// shutdown timeout, stops for a context that ended before it listened, and
// returns the error of a listener that cannot bind.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/config"
	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/rs/zerolog"
)

// freePort has the OS pick a free port on loopback.
const freePort = "127.0.0.1:0"

// listenConfig is a fiber.listen section for the tests. bound, when set,
// is told the address once the listener exists.
func listenConfig(bound func(net.Addr)) *config.ListenConfig {
	return &config.ListenConfig{ListenConfig: &fiber.ListenConfig{
		ListenerNetwork:       fiber.NetworkTCP4,
		ShutdownTimeout:       5 * time.Second,
		DisableStartupMessage: true,
		ListenerAddrFunc:      bound,
	}}
}

// shutdownDuring serves an app whose one handler takes d, ends the context
// once a request has reached that handler, and returns when Serve has: the
// body the request gets, whether the handler was done by then, and the log.
func shutdownDuring(t *testing.T, d, timeout time.Duration) (
	body <-chan string, finished bool, logs string) {
	t.Helper()
	addr := make(chan string, 1)
	cfg := listenConfig(func(a net.Addr) { addr <- a.String() })
	cfg.ShutdownTimeout = timeout

	app := fiber.New()
	started, done := make(chan struct{}), make(chan struct{})
	app.Get("/slow", func(c fiber.Ctx) error {
		close(started)
		time.Sleep(d)
		close(done)
		return c.SendString("done")
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out testutil.SyncBuffer
	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, zerolog.New(&out), app, freePort, cfg)
	}()

	url := "http://" + <-addr + "/slow"
	got := make(chan string, 1)
	go func() {
		client := &http.Client{
			Transport: &http.Transport{DisableKeepAlives: true},
		}
		resp, err := client.Get(url)
		if err != nil {
			got <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		got <- string(b)
	}()
	select {
	case <-started:
	case early := <-got:
		t.Fatalf("request failed before reaching the handler: %s", early)
	}
	cancel()

	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve = %v, want nil after a shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve still running 10s after the shutdown began")
	}
	select {
	case <-done:
		finished = true
	default:
	}
	return got, finished, out.String()
}

// serveWithin runs Serve and fails the test if it has not returned within
// d, instead of hanging until go test's own timeout.
func serveWithin(
	t *testing.T,
	d time.Duration,
	ctx context.Context,
	addr string,
	cfg *config.ListenConfig,
) error {
	t.Helper()
	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, zerolog.Nop(), fiber.New(), addr, cfg)
	}()
	select {
	case err := <-served:
		return err
	case <-time.After(d):
		t.Fatalf("Serve still running after %s", d)
		return nil
	}
}

// Serve must not return, and so let the caller close the database, until a
// request in flight when the signal arrived has been answered. This is the
// Fiber behaviour Serve relies on GracefulContext for.
func TestServeDrainsBeforeReturning(t *testing.T) {
	t.Parallel()
	body, finished, logs := shutdownDuring(t,
		500*time.Millisecond, 5*time.Second)
	if !finished {
		t.Fatal("Serve returned before the in-flight request finished")
	}
	if got := <-body; got != "done" {
		t.Errorf("in-flight request got %q, want done", got)
	}
	if !strings.Contains(logs, "server stopped cleanly") {
		t.Errorf("the end of the drain was not logged:\n%s", logs)
	}
}

// A drain that outruns fiber.listen.shutdown_timeout is logged as an error
// but returns nil: a slow request is not a failed process.
func TestServeTimedOutDrainIsNoError(t *testing.T) {
	t.Parallel()
	_, finished, logs := shutdownDuring(t, time.Second,
		100*time.Millisecond)
	if finished {
		t.Fatal("the request did not outlast the shutdown timeout")
	}
	if !strings.Contains(logs, "graceful shutdown timed out") {
		t.Errorf("the timeout was not logged:\n%s", logs)
	}
}

// A signal that lands before Serve is called still stops it, instead of
// leaving it serving after the shutdown. The caller's cfg stays as it was.
func TestServeSignalBeforeListen(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	cfg := listenConfig(nil)
	if err := serveWithin(t, 2*time.Second, ctx, freePort, cfg); err != nil {
		t.Errorf("Serve = %v, want nil after a shutdown", err)
	}
	if cfg.GracefulContext != nil {
		t.Error("Serve wrote its context into the caller's cfg")
	}
}

// A listener that cannot bind ends Serve with that error, not by waiting
// for a signal that will never drain anything.
func TestServeBindFailure(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp4", freePort)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	err = serveWithin(t, 2*time.Second, t.Context(), ln.Addr().String(),
		listenConfig(nil))
	if op, ok := errors.AsType[*net.OpError](err); !ok ||
		op.Op != "listen" {
		t.Errorf("Serve on a taken port = %v, want the listen error", err)
	}
}
