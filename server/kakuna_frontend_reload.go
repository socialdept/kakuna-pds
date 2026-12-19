package server

import (
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// A running server reads its frontend again on SIGHUP, and on a page load after bundle-manifest.json or the folder
// KAKUNA_FRONTEND points to changed. An operator can then swap the pages without a restart: build the new frontend in a
// folder of its own, then point a symlink at it. A new build is checked in full before it replaces the old one, and a
// build that fails a check is logged and never served, so a bad reload leaves the pages as they were.

const (
	// kakunaFrontendCheckEvery is how often page loads look for a new build.
	kakunaFrontendCheckEvery = time.Second
	// kakunaFrontendRetryEvery is how often a build that failed its checks is read again while nothing about it
	// changes, for a copy that was still being written.
	kakunaFrontendRetryEvery = 10 * time.Second
	// kakunaFrontendAssetGrace is how long a replaced frontend's files are still served, so a page opened before the
	// swap can load the chunks it imports later.
	kakunaFrontendAssetGrace = time.Hour
	// kakunaFrontendRetiredMax caps how many replaced frontends are held for their grace period.
	kakunaFrontendRetiredMax = 4
)

type kakunaFrontendState struct {
	// current is the frontend pages are drawn with. A page reads it once, so it gets all of one build.
	current atomic.Pointer[kakunaFrontendConfig]
	// retired are the frontends current replaced, still served as files until their grace period ends.
	retired atomic.Pointer[[]kakunaRetiredFrontend]
	// checked is when a page load last looked for a new build, in Unix nanoseconds.
	checked atomic.Int64

	// mu runs one reload at a time. failed and failedAt are the last build refused, so it is logged once.
	mu       sync.Mutex
	failed   kakunaFrontendStamp
	failedAt time.Time
	getenv   func(string) string
}

type kakunaRetiredFrontend struct {
	config *kakunaFrontendConfig
	until  time.Time
}

var (
	kakunaFrontendStates sync.Map // *Server to *kakunaFrontendState
	kakunaSIGHUP         sync.Once
)

// kakunaFrontend is the frontend to draw a page with, read from the environment on first use. A setting or a frontend
// it cannot use at start-up stops the server, as the moderation settings do.
func (s *Server) kakunaFrontend() *kakunaFrontendConfig {
	st := s.kakunaFrontendState()
	if st.due() {
		s.kakunaReloadFrontend(false)
	}
	return st.current.Load()
}

func (s *Server) kakunaFrontendState() *kakunaFrontendState {
	if v, ok := kakunaFrontendStates.Load(s); ok {
		return v.(*kakunaFrontendState)
	}
	c, err := kakunaFrontendFromEnv(os.Getenv, s.config.Hostname)
	if err != nil {
		panic(err)
	}
	s.kakunaUseFrontend(c, os.Getenv)
	v, _ := kakunaFrontendStates.Load(s)
	return v.(*kakunaFrontendState)
}

// kakunaUseFrontend makes c the server's frontend, read again from getenv on every reload.
func (s *Server) kakunaUseFrontend(c *kakunaFrontendConfig, getenv func(string) string) {
	st := &kakunaFrontendState{getenv: getenv}
	st.current.Store(c)
	st.checked.Store(time.Now().UnixNano())
	kakunaFrontendStates.Store(s, st)
	for _, w := range c.warnings {
		s.logger.Warn("frontend: "+w, "dir", c.dir)
	}
	kakunaSIGHUP.Do(func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGHUP)
		go func() {
			for range ch {
				KakunaReloadFrontends()
			}
		}()
	})
}

// due reports whether this page load should look for a new build, at most once every kakunaFrontendCheckEvery.
func (st *kakunaFrontendState) due() bool {
	if st.current.Load().kind == "" {
		return false
	}
	last, now := st.checked.Load(), time.Now().UnixNano()
	return now-last >= int64(kakunaFrontendCheckEvery) && st.checked.CompareAndSwap(last, now)
}

// KakunaReloadFrontends reads every running server's frontend again. SIGHUP calls it.
func KakunaReloadFrontends() {
	kakunaFrontendStates.Range(func(k, _ any) bool {
		k.(*Server).kakunaReloadFrontend(true)
		return true
	})
}

// kakunaReloadFrontend reads the frontend again and swaps it in when it passes every check. A page load (force false)
// reads it only when its stamp changed, and never waits for a reload already running.
func (s *Server) kakunaReloadFrontend(force bool) {
	st := s.kakunaFrontendState()
	if force {
		st.mu.Lock()
	} else if !st.mu.TryLock() {
		return
	}
	defer st.mu.Unlock()
	old := st.current.Load()
	if old.kind == "" {
		return
	}
	stamp, _ := kakunaFrontendStampOf(old.path)
	if !force && stamp == old.stamp {
		return
	}
	if !force && stamp == st.failed && time.Since(st.failedAt) < kakunaFrontendRetryEvery {
		return
	}
	fresh, err := kakunaFrontendFromEnv(st.getenv, s.config.Hostname)
	if err != nil {
		if stamp != st.failed || force {
			s.logger.Error("frontend: the new build was refused, and the pages stay on the one already served", "error", err, "serving", old.dir)
		}
		st.failed, st.failedAt = stamp, time.Now()
		return
	}
	st.failed = kakunaFrontendStamp{}
	if fresh.stamp == old.stamp {
		s.logger.Info("frontend: the build is unchanged", "dir", old.dir)
		return
	}
	now := time.Now()
	retired := []kakunaRetiredFrontend{{config: old, until: now.Add(kakunaFrontendAssetGrace)}}
	if prev := st.retired.Load(); prev != nil {
		for _, r := range *prev {
			if now.Before(r.until) && len(retired) < kakunaFrontendRetiredMax {
				retired = append(retired, r)
			}
		}
	}
	st.retired.Store(&retired)
	st.current.Store(fresh)
	for _, w := range fresh.warnings {
		s.logger.Warn("frontend: "+w, "dir", fresh.dir)
	}
	s.logger.Info("frontend: now serving a new build", "kind", fresh.kind, "dir", fresh.dir, "replaced", old.dir)
}

// kakunaFrontendAsset finds one of the frontend's files by name, in the current build or one replaced within its
// grace period.
func (s *Server) kakunaFrontendAsset(name string) (kakunaAsset, bool) {
	st := s.kakunaFrontendState()
	if a, ok := s.kakunaFrontend().assets[name]; ok {
		return a, true
	}
	if retired := st.retired.Load(); retired != nil {
		now := time.Now()
		for _, r := range *retired {
			if a, ok := r.config.assets[name]; ok && now.Before(r.until) {
				return a, true
			}
		}
	}
	return kakunaAsset{}, false
}
