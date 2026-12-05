package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

// kakunaServe runs Serve on a free address with a slow route added, and returns the address and a function that asks
// the server to stop and waits for Serve to return.
func kakunaServe(t *testing.T, s *Server, slow time.Duration) (string, func() (error, time.Duration)) {
	t.Helper()
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.echo.GET("/kakuna-slow", func(e echo.Context) error {
		time.Sleep(slow)
		return e.String(http.StatusOK, "finished")
	})
	addr := reserveTCPAddr(t)
	s.httpd = &http.Server{Addr: addr, Handler: s.echo}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(cancel)

	deadline := time.Now().Add(5 * time.Second)
	for {
		if res, err := http.Get("http://" + addr + "/xrpc/_health"); err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return addr, func() (error, time.Duration) {
		start := time.Now()
		cancel()
		select {
		case err := <-done:
			return err, time.Since(start)
		case <-time.After(15 * time.Second):
			t.Fatal("Serve did not return after shutdown")
			return nil, 0
		}
	}
}

func TestKakunaShutdownFinishesRequestsInFlight(t *testing.T) {
	s := newTestServer(t)
	addr, stop := kakunaServe(t, s, 500*time.Millisecond)

	type result struct {
		code int
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		res, err := http.Get("http://" + addr + "/kakuna-slow")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		got <- result{code: res.StatusCode, body: string(b)}
	}()
	time.Sleep(100 * time.Millisecond) // the request is in flight

	if err, _ := stop(); err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	r := <-got
	if r.err != nil || r.code != http.StatusOK || r.body != "finished" {
		t.Fatalf("the request in flight was cut off: %+v", r)
	}
	if _, err := http.Get("http://" + addr + "/xrpc/_health"); err == nil {
		t.Fatal("the server still accepts connections after shutdown")
	}
}

func TestKakunaShutdownClosesAfterTheTimeout(t *testing.T) {
	t.Setenv("KAKUNA_SHUTDOWN_TIMEOUT", "0.3")
	s := newTestServer(t)
	addr, stop := kakunaServe(t, s, 10*time.Second)

	go func() {
		if res, err := http.Get("http://" + addr + "/kakuna-slow"); err == nil {
			res.Body.Close()
		}
	}()
	time.Sleep(100 * time.Millisecond)

	err, took := stop()
	if err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	if took > 3*time.Second {
		t.Fatalf("shutdown waited %v for a request past the timeout", took)
	}
}

func TestKakunaShutdownSendsSubscribersACloseFrame(t *testing.T) {
	s := newSubscribeTestServer(t)
	addr, stop := kakunaServe(t, s, 0)

	c := dialSubscribeRepos(t, "ws://"+addr+"/xrpc/com.atproto.sync.subscribeRepos", nil)
	defer c.Close()
	closed := make(chan error, 1)
	go func() {
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				closed <- err
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)

	err, took := stop()
	if err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	if took > 3*time.Second {
		t.Fatalf("shutdown took %v with a subscriber connected", took)
	}
	select {
	case err := <-closed:
		var ce *websocket.CloseError
		if !errors.As(err, &ce) || ce.Code != websocket.CloseGoingAway {
			t.Fatalf("the subscriber saw %v, want a going-away close frame", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the subscriber was never closed")
	}
}

func TestKakunaShutdownTimeoutSetting(t *testing.T) {
	cases := map[string]time.Duration{"": kakunaDefaultShutdownTimeout, "2": 2 * time.Second, "0.5": 500 * time.Millisecond, "-1": kakunaDefaultShutdownTimeout, "soon": kakunaDefaultShutdownTimeout}
	for v, want := range cases {
		if got := kakunaShutdownTimeout(func(string) string { return v }); got != want {
			t.Fatalf("KAKUNA_SHUTDOWN_TIMEOUT=%q gives %v, want %v", v, got, want)
		}
	}
}
