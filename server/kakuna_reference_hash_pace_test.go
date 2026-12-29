package server

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The load is the share of the cgroup's CPU limit used over a window.
func TestKakunaCgroupLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cpu.max", "25000 100000\n")
	write("cpu.stat", "usage_usec 1000000\nuser_usec 1\n")
	c := kakunaCgroup{dir: dir}
	if got := c.cores(); got != 0.25 {
		t.Fatalf("cores %v, want 0.25", got)
	}

	// 40 ms of CPU in a 200 ms window at 0.25 cores is 80% of the limit.
	go func() {
		time.Sleep(kakunaLoadWindow / 2)
		write("cpu.stat", "usage_usec "+strconv.Itoa(1000000+40000)+"\n")
	}()
	l, ok := c.load(nil)
	if !ok || l < 0.7 || l > 0.85 {
		t.Fatalf("load %v %v, want about 0.8", l, ok)
	}

	// Without a limit the cores are GOMAXPROCS. Without cpu.stat there is no load, and the fixed rest is used.
	write("cpu.max", "max 100000\n")
	if c.cores() < 1 {
		t.Fatalf("cores without a limit: %v", c.cores())
	}
	if kakunaWaitForSpareCPU(kakunaCgroup{dir: t.TempDir()}, 0.5, nil) {
		t.Fatal("no cpu.stat should fall back to the fixed rest")
	}
}

func TestKakunaHashLoadLimit(t *testing.T) {
	for v, want := range map[string]float64{"": 0.5, "30": 0.3, " 75 ": 0.75, "100": 1, "0": 0.5, "150": 0.5, "half": 0.5} {
		if got := kakunaHashLoadLimit(func(string) string { return v }); got != want {
			t.Errorf("KAKUNA_REFERENCE_HASH_LOAD=%q: %v, want %v", v, got, want)
		}
	}
}

// After a hash the pacer pauses as long as it took, then waits for spare CPU. Without a cgroup to read, it pauses
// kakunaHashFallbackRest times as long as the hash took.
func TestKakunaHashPacer(t *testing.T) {
	took := 30 * time.Millisecond

	idle := t.TempDir()
	if err := os.WriteFile(filepath.Join(idle, "cpu.stat"), []byte("usage_usec 1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	kakunaHashPacer{cgroup: kakunaCgroup{dir: idle}, limit: 0.5}.wait(took, nil)
	if d := time.Since(start); d < took+kakunaLoadWindow || d > took+3*kakunaLoadWindow {
		t.Fatalf("an idle server paused %v, want the hash's time and one window", d)
	}

	start = time.Now()
	kakunaHashPacer{cgroup: kakunaCgroup{dir: t.TempDir()}, limit: 0.5}.wait(took, nil)
	if d := time.Since(start); d < kakunaHashFallbackRest*took || d > kakunaHashFallbackRest*took+200*time.Millisecond {
		t.Fatalf("without a cgroup it paused %v, want %v", d, kakunaHashFallbackRest*took)
	}

	stop := make(chan struct{})
	close(stop)
	start = time.Now()
	kakunaHashPacer{cgroup: kakunaCgroup{dir: idle}, limit: 0.5}.wait(time.Minute, stop)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("shutdown should end the pause, it took %v", d)
	}
}
