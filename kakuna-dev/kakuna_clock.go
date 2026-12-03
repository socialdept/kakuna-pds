//go:build ignore

// A movable wall clock for development builds. kakuna-dev/Dockerfile copies this file into the Go standard library's
// time package, without the build line above, and adds one call to it in time.Now. Go reads the clock straight from
// the kernel, so libfaketime and other preloaded libraries cannot move it, and Cocoon calls time.Now in too many places
// to hook each one.
//
// With KAKUNA_DEV_MODE on and KAKUNA_CLOCK_FILE set, time.Now adds the offset the file holds, written as +<seconds>,
// the format libfaketime reads. time.Now also runs inside the scheduler, where it can only load a number, so a
// goroutine reads the file every 10 ms, well inside the 100 ms ditto waits after moving it. A missing or unreadable
// file adds nothing. Only the wall clock moves: monotonic readings, and so timers and durations measured in the
// process, keep real time.

package time

import (
	"sync/atomic"
	"syscall"
)

// kakunaClockOffset is how far the wall clock is moved forward, in seconds. time.Now adds it.
var kakunaClockOffset atomic.Int64

func init() {
	switch dev, _ := syscall.Getenv("KAKUNA_DEV_MODE"); dev {
	case "1", "t", "T", "TRUE", "true", "True":
	default:
		return
	}
	path, _ := syscall.Getenv("KAKUNA_CLOCK_FILE")
	if path == "" {
		return
	}
	go func() {
		for {
			kakunaClockOffset.Store(kakunaReadOffset(path))
			Sleep(10 * Millisecond)
		}
	}()
}

// kakunaReadOffset parses +<seconds> from the file, or gives 0.
func kakunaReadOffset(path string) int64 {
	fd, err := syscall.Open(path, syscall.O_RDONLY, 0)
	if err != nil {
		return 0
	}
	defer syscall.Close(fd)
	var buf [32]byte
	n, err := syscall.Read(fd, buf[:])
	if err != nil || n <= 0 {
		return 0
	}
	var offset int64
	for i, c := range buf[:n] {
		switch {
		case i == 0 && c == '+':
		case c >= '0' && c <= '9':
			offset = offset*10 + int64(c-'0')
		case c == '\n' || c == ' ':
			return offset
		default:
			return 0
		}
	}
	return offset
}
