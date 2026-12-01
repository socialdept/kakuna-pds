package server

// kakunaRoutes registers the methods kakuna adds. It runs before the catch-all proxy route, which would otherwise
// answer them.
func (s *Server) kakunaRoutes() {
	admin, moderator := s.handleAdminMiddleware, s.handleModeratorMiddleware
	s.echo.GET("/xrpc/com.atproto.admin.getAccountInfo", s.kakunaAdminGetAccountInfo, moderator)
	s.echo.GET("/xrpc/com.atproto.admin.getAccountInfos", s.kakunaAdminGetAccountInfos, moderator)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountHandle", s.kakunaAdminUpdateAccountHandle, admin)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountEmail", s.kakunaAdminUpdateAccountEmail, admin)
	s.echo.POST("/xrpc/com.atproto.admin.updateAccountPassword", s.kakunaAdminUpdateAccountPassword, admin)
	s.echo.POST("/xrpc/com.atproto.admin.deleteAccount", s.kakunaAdminDeleteAccount, admin)
	s.echo.POST("/xrpc/com.atproto.admin.sendEmail", s.kakunaAdminSendEmail, moderator)
	s.echo.GET("/xrpc/com.atproto.admin.getInviteCodes", s.kakunaAdminGetInviteCodes, moderator)
	s.echo.POST("/xrpc/com.atproto.admin.disableInviteCodes", s.kakunaAdminDisableInviteCodes, moderator)
	s.echo.POST("/xrpc/com.atproto.admin.disableAccountInvites", s.kakunaAdminSetAccountInvites(true), moderator)
	s.echo.POST("/xrpc/com.atproto.admin.enableAccountInvites", s.kakunaAdminSetAccountInvites(false), moderator)
}
