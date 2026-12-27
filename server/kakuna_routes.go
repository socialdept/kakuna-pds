package server

// kakunaRoutes registers the methods kakuna adds. It runs before the catch-all proxy route, which would otherwise
// answer them.
func (s *Server) kakunaRoutes() {
	s.kakunaModeration()
	s.echo.GET("/", s.kakunaRoot)
	kakunaSetLastBackupFile(kakunaStateFile(s.dbName, "last-backup.txt"))
	s.kakunaBackupStatus() // sets the backup metric from the last run
	if s.dbType != "postgres" {
		s.kakunaRemoveBackupLeftovers()
	}
	go s.kakunaBlobSweepRoutine()
	go s.kakunaAccountWebhookRoutine()
	s.echo.IPExtractor = s.kakunaLiveIPExtractor()
	s.echo.Use(s.kakunaSettingsMiddleware)
	s.echo.Use(s.kakunaWebsocketMiddleware)
	s.echo.Use(s.kakunaRateLimitMiddleware)
	s.echo.Use(s.kakunaPageOriginMiddleware)
	admin := s.handleAdminMiddleware
	// Replaces Cocoon's route, registered earlier, so the moderation service can read preferences too. Cocoon's
	// session middleware refuses the moderation service's token before any handler runs, so a hook in the handler
	// cannot do this.
	s.echo.GET("/xrpc/app.bsky.actor.getPreferences", s.kakunaGetPreferences)
	s.echo.GET("/xrpc/garden.kakuna.admin.getSettings", s.kakunaAdminGetSettings, admin)
	s.echo.POST("/xrpc/garden.kakuna.admin.updateSettings", s.kakunaAdminUpdateSettings, admin)
	s.kakunaUsageRoutes(admin)
	s.echo.GET(kakunaGetBackupPath, s.kakunaAdminGetBackup, admin)
	s.kakunaFrontendRoutes()
}
