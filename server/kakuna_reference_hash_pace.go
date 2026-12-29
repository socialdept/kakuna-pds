package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The reference hash worker hashes when the server has CPU to spare. After each hash it pauses as long as the hash
// took, so it never takes more than half the CPU, then waits until the server used less than
// KAKUNA_REFERENCE_HASH_LOAD percent of its CPU limit over a short window. It hashes at least once every
// kakunaHashMaxWait, so a server that stays busy still clears its queue. The limit and the use come from the cgroup's
// cpu.max and cpu.stat. Where those cannot be read, it pauses kakunaHashFallbackRest times as long as each hash took.

const (
	kakunaDefaultHashLoad  = 50
	kakunaLoadWindow       = 200 * time.Millisecond
	kakunaHashMaxWait      = 30 * time.Second
	kakunaHashFallbackRest = 9
)

// kakunaHashLoadLimit is KAKUNA_REFERENCE_HASH_LOAD as a share of the CPU limit, 0.5 when unset or out of range.
func kakunaHashLoadLimit(getenv func(string) string) float64 {
	if n, err := strconv.ParseFloat(strings.TrimSpace(getenv("KAKUNA_REFERENCE_HASH_LOAD")), 64); err == nil && n > 0 && n <= 100 {
		return n / 100
	}
	return kakunaDefaultHashLoad / 100.0
}

type kakunaHashPacer struct {
	cgroup kakunaCgroup
	limit  float64
}

// wait pauses after a hash that took took, until the next may start or shutdown begins.
func (p kakunaHashPacer) wait(took time.Duration, stop <-chan struct{}) {
	if !kakunaSleep(took, stop) {
		return
	}
	if !kakunaWaitForSpareCPU(p.cgroup, p.limit, stop) {
		kakunaSleep((kakunaHashFallbackRest-1)*took, stop)
	}
}

// kakunaSleep sleeps for d, and reports false when shutdown began first.
func kakunaSleep(d time.Duration, stop <-chan struct{}) bool {
	select {
	case <-stop:
		return false
	case <-time.After(d):
		return true
	}
}

// kakunaCgroup reads a cgroup v2 directory's CPU use.
type kakunaCgroup struct{ dir string }

// usage is cpu.stat's usage_usec.
func (c kakunaCgroup) usage() (time.Duration, bool) {
	b, err := os.ReadFile(filepath.Join(c.dir, "cpu.stat"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return time.Duration(n) * time.Microsecond, err == nil
		}
	}
	return 0, false
}

// cores is cpu.max's quota over its period, or GOMAXPROCS without a limit.
func (c kakunaCgroup) cores() float64 {
	b, err := os.ReadFile(filepath.Join(c.dir, "cpu.max"))
	if err == nil {
		if f := strings.Fields(string(b)); len(f) == 2 && f[0] != "max" {
			quota, err1 := strconv.ParseFloat(f[0], 64)
			period, err2 := strconv.ParseFloat(f[1], 64)
			if err1 == nil && err2 == nil && quota > 0 && period > 0 {
				return quota / period
			}
		}
	}
	return float64(runtime.GOMAXPROCS(0))
}

// load is the share of the CPU limit used over one window, which it waits out. It reads the limit each time, since it
// can change while the server runs.
func (c kakunaCgroup) load(stop <-chan struct{}) (float64, bool) {
	before, ok := c.usage()
	if !ok {
		return 0, false
	}
	start := time.Now()
	if !kakunaSleep(kakunaLoadWindow, stop) {
		return 0, true
	}
	after, ok := c.usage()
	if !ok {
		return 0, false
	}
	return float64(after-before) / (float64(time.Since(start)) * c.cores()), true
}

// kakunaWaitForSpareCPU returns once the CPU has room for a hash, kakunaHashMaxWait has passed, or shutdown begins. It
// reports false where the load cannot be read.
func kakunaWaitForSpareCPU(c kakunaCgroup, limit float64, stop <-chan struct{}) bool {
	deadline := time.Now().Add(kakunaHashMaxWait)
	for time.Now().Before(deadline) {
		l, ok := c.load(stop)
		if !ok {
			return false
		}
		if l < limit {
			return true
		}
	}
	return true
}
