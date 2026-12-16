package server

import "github.com/labstack/echo/v4"

// kakunaRoutes registers the methods kakuna adds. It runs before the catch-all proxy route, which would otherwise
// answer them.
func (s *Server) kakunaRoutes() {
	s.kakunaModeration()
	s.echo.GET("/", s.kakunaRoot)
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
	admin, moderator := s.handleAdminMiddleware, s.handleModeratorMiddleware
	// Replaces Cocoon's route, registered earlier, so the moderation service can read preferences too.
	s.echo.GET("/xrpc/app.bsky.actor.getPreferences", s.kakunaGetPreferences)
	s.echo.GET("/xrpc/com.atproto.admin.getAccountInfo", s.kakunaAdminGetAccountInfo, moderator)
	s.echo.GET("/xrpc/com.atproto.admin.getAccountInfos", s.kakunaAdminGetAccountInfos, moderator)
	s.echo.GET("/xrpc/garden.kakuna.admin.getSettings", s.kakunaAdminGetSettings, admin)
	s.echo.POST("/xrpc/garden.kakuna.admin.updateSettings", s.kakunaAdminUpdateSettings, admin)
	s.kakunaUsageRoutes(admin)
	s.echo.GET(kakunaGetBackupPath, s.kakunaAdminGetBackup, admin)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountHandle", s.kakunaAdminUpdateAccountHandle, admin)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountEmail", s.kakunaAdminUpdateAccountEmail, admin)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountPassword", s.kakunaAdminUpdateAccountPassword, admin)
	s.echo.POST("/xrpc/com.atproto.admin.deleteAccount", s.kakunaAdminDeleteAccount, admin)
	s.echo.POST("/xrpc/com.atproto.admin.sendEmail", s.kakunaAdminSendEmail, moderator)
	s.echo.GET("/xrpc/com.atproto.admin.getInviteCodes", s.kakunaAdminGetInviteCodes, moderator)
	s.echo.POST("/xrpc/com.atproto.admin.disableInviteCodes", s.kakunaAdminDisableInviteCodes, moderator)
	s.echo.POST("/xrpc/com.atproto.admin.disableAccountInvites", s.kakunaAdminSetAccountInvites(true), moderator)
	s.echo.POST("/xrpc/com.atproto.admin.enableAccountInvites", s.kakunaAdminSetAccountInvites(false), moderator)
	session := []echo.MiddlewareFunc{s.handleLegacySessionMiddleware, s.handleOauthSessionMiddleware}
	s.echo.POST("/xrpc/com.atproto.server.createAppPassword", s.kakunaCreateAppPassword, session...)
	s.echo.GET("/xrpc/com.atproto.server.listAppPasswords", s.kakunaListAppPasswords, session...)
	s.echo.GET("/xrpc/com.atproto.server.getAccountInviteCodes", s.kakunaGetAccountInviteCodes, session...)
	s.echo.POST("/xrpc/com.atproto.server.revokeAppPassword", s.kakunaRevokeAppPassword, session...)
	s.kakunaFrontendRoutes()
	s.kakunaWrongMethodRoutes()
}
