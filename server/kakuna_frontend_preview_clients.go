package server

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/client"
	"github.com/haileyok/cocoon/oauth/scopes"
)

// The apps the authorize page can be shown for. The sample apps cover the cases a page has to lay out: a full app, one
// with no logo or links, one with a long name and a loopback development client. A real app is loaded by its
// client_id URL, through the server's own metadata checks. That fetch is the only request the preview makes, and only
// when asked.

type kakunaPreviewClient struct {
	label    string
	metadata map[string]any
}

const kakunaPreviewLoopbackClientID = "http://localhost"

// kakunaPreviewSampleClients are the sample apps, the first being the default.
func kakunaPreviewSampleClients() []kakunaPreviewClient {
	loopback, _ := client.NewManager(client.ManagerArgs{}).GetMetadata(context.Background(), kakunaPreviewLoopbackClientID)
	return []kakunaPreviewClient{
		{label: "Example App", metadata: kakunaPreviewClientMetadata()},
		{label: "No logo or links", metadata: map[string]any{
			"client_id": "https://notes.example.net/client-metadata.json", "client_name": "Plain Notes",
			"client_uri": "https://notes.example.net", "redirect_uris": []string{"https://notes.example.net/callback"},
			"scope": kakunaPreviewScope, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
			"token_endpoint_auth_method": "none", "application_type": "web", "dpop_bound_access_tokens": true,
		}},
		{label: "Long name", metadata: map[string]any{
			"client_id":   "https://studio.example.org/oauth/client-metadata.json",
			"client_name": "Northwind Community Photography Studio and Darkroom Scheduling Assistant",
			"client_uri":  "https://studio.example.org", "logo_uri": kakunaPreviewAvatar("N", "#7c3aed"),
			"tos_uri": "https://studio.example.org/terms", "policy_uri": "https://studio.example.org/privacy",
			"redirect_uris": []string{"https://studio.example.org/callback"}, "scope": kakunaPreviewScope,
			"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
			"token_endpoint_auth_method": "none", "application_type": "web", "dpop_bound_access_tokens": true,
		}},
		{label: "Loopback development client", metadata: kakunaClientMetadataJSON(loopback)},
	}
}

// kakunaPreviewDefaultClientID is the sample app the scenarios open with.
var kakunaPreviewDefaultClientID = kakunaPreviewClientID

// client is the visitor's chosen app, or the default when the choice is gone.
func (v *kakunaPreviewVisitor) client() map[string]any {
	if m, ok := v.clients[v.clientID]; ok {
		return m
	}
	for _, c := range kakunaPreviewSampleClients() {
		if c.metadata["client_id"] == v.clientID {
			return c.metadata
		}
	}
	return kakunaPreviewClientMetadata()
}

func (v *kakunaPreviewVisitor) hasClient(id string) bool {
	if _, ok := v.clients[id]; ok {
		return true
	}
	for _, c := range kakunaPreviewSampleClients() {
		if c.metadata["client_id"] == id {
			return true
		}
	}
	return false
}

// redirectURI is where the app's codes go back to: its first redirect URI.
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

// scope is what a scenario asks for. A loaded app asks for its own scope, unless it names permission sets, which the
// preview cannot fetch. The space scenario always asks for the sample space.
func (v *kakunaPreviewVisitor) scope(sc kakunaPreviewScenario) string {
	if sc.scope == kakunaPreviewSpaceScope {
		return sc.scope
	}
	m, loaded := v.clients[v.clientID]
	if !loaded {
		return sc.scope
	}
	scope, _ := m["scope"].(string)
	if scope == "" || strings.Contains(scope, "include:") {
		return sc.scope
	}
	if _, err := scopes.ParseList(scope); err != nil {
		return sc.scope
	}
	return scope
}

// kakunaPreviewLoadClient fetches an app's client metadata by its client_id URL, with the server's checks and its
// guard against private addresses.
func kakunaPreviewLoadClient(ctx context.Context, clientID string) (map[string]any, error) {
	u, err := url.Parse(strings.TrimSpace(clientID))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("a client_id is an https URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	m, err := client.NewManager(client.ManagerArgs{Cli: helpers.NewSafeFetchClient()}).GetMetadata(ctx, u.String())
	if err != nil {
		return nil, err
	}
	return kakunaClientMetadataJSON(m), nil
}
