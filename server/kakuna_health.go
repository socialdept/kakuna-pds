package server

import (
	"context"
	"time"
)

// kakunaDatabaseDown runs `select 1`, as the reference's health check does, so a PDS that has lost its database
// answers 503 and its supervisor can see it.
func (s *Server) kakunaDatabaseDown(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.db.Client().WithContext(ctx).Exec("select 1").Error; err != nil {
		s.logger.Error("failed health check", "err", err)
		return true
	}
	return false
}
