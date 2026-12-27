package server

import "github.com/labstack/echo/v4"

func (s *Server) handleHealth(e echo.Context) error {
	if s.kakunaDatabaseDown(e.Request().Context()) { // kakuna: answer 503 when the database is unreachable
		return e.JSON(503, map[string]any{"version": "kakuna " + s.config.Version, "error": "Service Unavailable"}) // kakuna
	} // kakuna
	body := map[string]any{
		"version": "kakuna " + s.config.Version, // kakuna: kakuna and its release tag
	}
	if s.config.SpacesMigration.State != spacesMigrationComplete {
		progress, err := s.spacesMigrationProgress(e.Request().Context())
		if err != nil {
			s.logger.Error("error summarizing spaces migration", "error", err)
		} else {
			body["spacesMigration"] = progress
		}
	}
	s.kakunaHealthBody(body) // kakuna: when the last backup finished
	return e.JSON(200, body)
}
