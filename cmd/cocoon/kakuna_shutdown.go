package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// kakunaSignalContext ends on SIGTERM or SIGINT, which is how Docker and systemd stop the PDS, so the server can finish
// what is in flight. A second signal stops the process at once.
func kakunaSignalContext() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx
}
