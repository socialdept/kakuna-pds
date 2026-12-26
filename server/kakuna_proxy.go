package server

import "github.com/haileyok/cocoon/internal/helpers"

// proxySchemeAllowed is https, or http as well in development mode.
func proxySchemeAllowed(scheme string) bool {
	return scheme == "https" || (scheme == "http" && helpers.DevMode())
}
