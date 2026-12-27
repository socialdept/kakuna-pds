package server

import (
	"context"
	"time"
)

// kakunaDatabaseDown runs `select 1`, as the reference's health check does, so a PDS that has lost its database
// answers 503 and its supervisor can see it. A caller that hangs up does not end the check, so it never reads as the
// database's failure.
func (s *Server) kakunaDatabaseDown(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.db.Client().WithContext(ctx).Exec("select 1").Error; err != nil {
		s.logger.Error("failed health check", "err", err)
		return true
	}
	return false
}

// kakunaHealthBody adds the backup status when backups are on. A stale backup does not fail the check, since a
// supervisor would restart a PDS that is otherwise fine.
func (s *Server) kakunaHealthBody(body map[string]any) {
	if status := s.kakunaBackupStatus(); status != nil {
		body["backup"] = status
	}
}
