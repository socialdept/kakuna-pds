package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

// Graceful shutdown. When the PDS is asked to stop, it stops accepting connections, lets the requests in flight finish,
// sends every firehose subscriber a close frame, cancels a backup or blob sweep that is running and waits for the
// background workers, all within KAKUNA_SHUTDOWN_TIMEOUT. Whatever is still running then is closed.

// kakunaDefaultShutdownTimeout fits inside Docker's default ten seconds between SIGTERM and SIGKILL.
const kakunaDefaultShutdownTimeout = 8 * time.Second

func kakunaShutdownTimeout(getenv func(string) string) time.Duration {
	v := strings.TrimSpace(getenv("KAKUNA_SHUTDOWN_TIMEOUT"))
	if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
		return time.Duration(n * float64(time.Second))
	}
	return kakunaDefaultShutdownTimeout
}

// kakunaShutdownState tracks the websockets. net/http hands a websocket's connection over to its handler, so Shutdown
// neither waits for it nor tells it to stop.
type kakunaShutdownState struct {
	mu      sync.Mutex
	closing bool
	stop    chan struct{}
	sockets sync.WaitGroup
	work    sync.WaitGroup
}

// kakunaStartWork registers a background job that shutdown cancels and waits for, such as a backup. Its context ends
// when shutdown begins, and done must be called when the job returns. It returns false once shutdown has begun, and
// the job should not start.
func (s *Server) kakunaStartWork() (ctx context.Context, done func(), ok bool) {
	st := s.kakunaShutdownState()
	st.mu.Lock()
	if st.closing {
		st.mu.Unlock()
		return nil, nil, false
	}
	st.work.Add(1)
	st.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-st.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		cancel()
		st.work.Done()
	}, true
}

var kakunaShutdownStates sync.Map

func (s *Server) kakunaShutdownState() *kakunaShutdownState {
	st, _ := kakunaShutdownStates.LoadOrStore(s, &kakunaShutdownState{stop: make(chan struct{})})
	return st.(*kakunaShutdownState)
}

// kakunaWebsocketMiddleware ends a websocket's request context when the server shuts down, so its handler sends the
// close frame and returns, and counts the handler so shutdown can wait for it. A websocket opened during shutdown is
// refused.
func (s *Server) kakunaWebsocketMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		if !strings.EqualFold(e.Request().Header.Get("Upgrade"), "websocket") {
			return next(e)
		}
		st := s.kakunaShutdownState()
		st.mu.Lock()
		if st.closing {
			st.mu.Unlock()
			return e.JSON(http.StatusServiceUnavailable, map[string]string{"error": "ServiceUnavailable", "message": "the server is shutting down"})
		}
		st.sockets.Add(1)
		st.mu.Unlock()
		defer st.sockets.Done()

		ctx, cancel := context.WithCancel(e.Request().Context())
		defer cancel()
		go func() {
			select {
			case <-st.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		e.SetRequest(e.Request().WithContext(ctx))
		return next(e)
	}
}

// Cocoon's Start drains HTTP and the subscribeRepos streams itself. kakuna hooks in around that drain:
// kakunaBeginShutdown before it, KAKUNA_SHUTDOWN_TIMEOUT as its deadline, and kakunaFinishShutdown after it.

// kakunaBeginShutdown refuses new websockets and new background work (backups, sweeps), and ends the open websockets.
func (s *Server) kakunaBeginShutdown() {
	s.logger.With("name", "shutdown").Info("shutting down, finishing requests in flight")
	st := s.kakunaShutdownState()
	st.mu.Lock()
	if !st.closing {
		st.closing = true
		close(st.stop)
	}
	st.mu.Unlock()
}

// kakunaFinishShutdown waits for the websockets and the background work to finish. Both end once
// kakunaBeginShutdown has run.
func (s *Server) kakunaFinishShutdown() {
	st := s.kakunaShutdownState()
	st.sockets.Wait()
	s.stopSpaceWorkers()
	st.work.Wait()
}

// kakunaShutdown runs the whole shutdown, for callers without Start's drain.
func (s *Server) kakunaShutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), kakunaShutdownTimeout(os.Getenv))
	defer cancel()
	s.kakunaBeginShutdown()
	err := s.httpd.Shutdown(ctx)
	if err != nil || ctx.Err() != nil {
		s.logger.With("name", "shutdown").Warn("shutdown timed out, closing what is left", "err", err)
		if cerr := s.httpd.Close(); cerr != nil && !errors.Is(cerr, http.ErrServerClosed) {
			err = errors.Join(err, cerr)
		}
	}
	s.kakunaFinishShutdown()
	if errors.Is(err, context.DeadlineExceeded) {
		return nil // what was left is closed, which is the timeout doing its job
	}
	return err
}
