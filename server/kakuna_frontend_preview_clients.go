package server

import (
	"context"

	"github.com/haileyok/cocoon/oauth/client"
)

// The apps the authorize page is shown for: the sample app, and a loopback development client, which has no metadata
// document of its own and is described by the server.

const kakunaPreviewLoopbackClientID = "http://localhost"

// kakunaPreviewClientFor is the app a scenario's request comes from.
func kakunaPreviewClientFor(sc kakunaPreviewScenario) map[string]any {
	if sc.client == kakunaPreviewLoopbackClientID {
		m, _ := client.NewManager(client.ManagerArgs{}).GetMetadata(context.Background(), kakunaPreviewLoopbackClientID)
		return kakunaClientMetadataJSON(m)
	}
	return kakunaPreviewClientMetadata()
}

// kakunaPreviewClientIDFor is the client_id a scenario's page is opened with.
func kakunaPreviewClientIDFor(sc kakunaPreviewScenario) string {
	if sc.client != "" {
		return sc.client
	}
	return kakunaPreviewClientID
}

// kakunaPreviewClientRedirectURI is where the app's codes go back to: its first redirect URI.
func kakunaPreviewClientRedirectURI(m map[string]any) string {
	switch uris := m["redirect_uris"].(type) {
	case []string:
		if len(uris) > 0 {
			return uris[0]
		}
	case []any:
		if len(uris) > 0 {
			s, _ := uris[0].(string)
			return s
		}
	}
	return kakunaPreviewRedirectURI
}
