package server

import (
	"errors"
	"net/url"

	"github.com/haileyok/cocoon/internal/helpers"
)

// errInvalidProxyHeader is a client error, answered 400 InvalidRequest like
// the reference PDS: the atproto-proxy header is malformed, or names a service
// its DID document does not list or gives an unusable endpoint.
var errInvalidProxyHeader = errors.New("invalid atproto-proxy header")

func isInvalidProxyHeader(err error) bool { return errors.Is(err, errInvalidProxyHeader) }

// proxyTarget is the upstream URL for a service endpoint: the inbound path and
// query on the endpoint's origin. Upstream prefixed "https://" to the whole
// endpoint, which broke any endpoint written with its scheme.
func proxyTarget(endpoint string, in *url.URL) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || !proxySchemeAllowed(u.Scheme) {
		return nil, errInvalidProxyHeader
	}
	out := *in
	out.Scheme = u.Scheme
	out.Host = u.Host
	return &out, nil
}

// proxySchemeAllowed is https, or http as well in development mode.
func proxySchemeAllowed(scheme string) bool {
	return scheme == "https" || (scheme == "http" && helpers.DevMode())
}
