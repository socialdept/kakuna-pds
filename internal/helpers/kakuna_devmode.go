package helpers

import (
	"log/slog"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/bluesky-social/gttp"
)

// Development mode relaxes network checks for local and test networks, like
// the reference PDS's PDS_DEV_MODE: outbound fetches may reach private and
// loopback addresses, service endpoints and OAuth clients may use plain http
// and hostnames such as .test, and lexicons may be fetched from any port.
// KAKUNA_DEV_MODE=true turns it on. Never in production.
var (
	devMode     atomic.Bool
	devModeOnce sync.Once
)

// DevMode reports whether KAKUNA_DEV_MODE is on.
func DevMode() bool {
	devModeOnce.Do(func() {
		on, _ := strconv.ParseBool(os.Getenv("KAKUNA_DEV_MODE"))
		devMode.Store(on)
		if on {
			slog.Warn("KAKUNA_DEV_MODE is on: outbound requests may reach private addresses and plain http endpoints")
		}
	})
	return devMode.Load()
}

// SetDevMode overrides KAKUNA_DEV_MODE, for tests.
func SetDevMode(on bool) {
	devModeOnce.Do(func() {})
	devMode.Store(on)
}

// SSRFOption is the IP policy for clients that fetch URLs an outside party
// chose: strict, or in development mode allowing private addresses.
func SSRFOption() gttp.Option {
	if DevMode() {
		return gttp.WithAllowPrivateRedirects()
	}
	return gttp.WithStrictSSRFProtection()
}
