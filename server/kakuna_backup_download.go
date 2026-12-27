package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haileyok/cocoon/metrics"
	"github.com/labstack/echo/v4"
)

// garden.kakuna.admin.getBackup builds the same zip as the S3 backups and `cocoon backup`, and sends it in the
// response, so a backup can be saved anywhere without S3 or a shell on the server. The zip is built on disk first, so
// its size and SHA-256 go out as headers before the body.

const kakunaGetBackupPath = "/xrpc/garden.kakuna.admin.getBackup"

func (s *Server) kakunaAdminGetBackup(e echo.Context) error {
	logger := s.logger.With("name", "kakunaAdminGetBackup")

	l, _ := kakunaBackupLocks.LoadOrStore(s, &sync.Mutex{})
	lock := l.(*sync.Mutex)
	if !lock.TryLock() {
		return e.JSON(http.StatusConflict, map[string]string{"error": "BackupInProgress", "message": "A backup is already being made. Try again once it finishes."})
	}
	work, done, ok := s.kakunaStartWork()
	if !ok {
		lock.Unlock()
		return e.JSON(http.StatusServiceUnavailable, map[string]string{"error": "ServiceUnavailable", "message": "The server is shutting down."})
	}
	defer done()
	// A shutdown cancels the build, the same as a client that goes away.
	ctx, cancel := context.WithCancel(e.Request().Context())
	defer cancel()
	defer context.AfterFunc(work, cancel)()

	archive, cleanup, missing, err := s.kakunaBackupArchive(ctx, os.Getenv)
	lock.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			metrics.BackupFailures.WithLabelValues().Inc()
			logger.Error("error creating backup archive", "err", err)
		}
		return e.JSON(http.StatusInternalServerError, map[string]string{"error": "InternalServerError", "message": "The backup could not be made."})
	}
	defer cleanup()
	if len(missing) > 0 {
		logger.Warn("backup is missing key files", "missing", missing)
	}

	f, err := os.Open(archive)
	if err != nil {
		logger.Error("error opening backup archive", "err", err)
		return e.JSON(http.StatusInternalServerError, map[string]string{"error": "InternalServerError", "message": "The backup could not be made."})
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		logger.Error("error reading backup archive", "err", err)
		return e.JSON(http.StatusInternalServerError, map[string]string{"error": "InternalServerError", "message": "The backup could not be made."})
	}

	name := "kakuna-backup-" + time.Now().UTC().Format("2006-01-02_15-04-05") + ".zip"
	header := e.Response().Header()
	header.Set(echo.HeaderContentType, "application/zip")
	header.Set(echo.HeaderContentLength, strconv.FormatInt(size, 10))
	header.Set(echo.HeaderContentDisposition, `attachment; filename="`+name+`"`)
	header.Set("Kakuna-Backup-Sha256", hex.EncodeToString(h.Sum(nil)))
	if len(missing) > 0 {
		header.Set("Kakuna-Backup-Missing", strings.Join(missing, ","))
	}
	e.Response().WriteHeader(http.StatusOK)
	if _, err := io.Copy(e.Response(), f); err != nil && ctx.Err() == nil {
		logger.Warn("backup download ended early", "err", err)
	}
	return nil
}
