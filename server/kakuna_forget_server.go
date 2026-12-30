package server

import "sync"

// kakunaServerStates is kakuna's state kept per server, outside the Server struct so Cocoon's files stay as they are.
var kakunaServerStates = []*sync.Map{
	&kakunaBackupLocks, &kakunaAccountWebhookConfigs, &kakunaFrontendStates, &kakunaEphemeralKeys,
	&kakunaModerationConfigs, &kakunaRateLimiters, &kakunaShutdownStates, &kakunaMailConfigs, &kakunaSecretsStates,
	&kakunaSettingsStates, &kakunaIPExtractors, &kakunaHashQueues,
}

// kakunaForgetServer drops a server from kakuna's per-server state, so it can be freed. A PDS runs one server for the
// life of the process, so only the tests, which make thousands, call it.
func kakunaForgetServer(s *Server) {
	for _, m := range kakunaServerStates {
		m.Delete(s)
	}
}

// kakunaStopAndForgetServer also stops the background work kakunaRoutes starts (the blob sweep, backups), which holds
// the server until told to stop. Only a server whose routes were added has any.
func kakunaStopAndForgetServer(s *Server) {
	if v, ok := kakunaShutdownStates.Load(s); ok {
		st := v.(*kakunaShutdownState)
		st.mu.Lock()
		if !st.closing {
			st.closing = true
			close(st.stop)
		}
		st.mu.Unlock()
		st.work.Wait()
	}
	kakunaForgetServer(s)
}
