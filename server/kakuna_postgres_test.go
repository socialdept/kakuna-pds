package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/haileyok/cocoon/internal/db"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Tests against a live PostgreSQL run when KAKUNA_TEST_POSTGRES_URL names a server and a database the user can
// create databases from, such as postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable. Each test gets
// a database of its own, dropped when it ends.

// kakunaPostgresTestDatabase creates an empty database and returns its connection string.
func kakunaPostgresTestDatabase(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("KAKUNA_TEST_POSTGRES_URL")
	if admin == "" {
		t.Skip("KAKUNA_TEST_POSTGRES_URL is not set")
	}
	conn, err := gorm.Open(postgres.Open(admin), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := conn.DB()
	b := make([]byte, 6)
	rand.Read(b)
	name := "kakuna_test_" + hex.EncodeToString(b)
	if err := conn.Exec("CREATE DATABASE " + name).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		pool.Close()
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// kakunaOpenPostgres opens a database and closes it when the test ends.
func kakunaOpenPostgres(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	conn, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if pool, err := conn.DB(); err == nil {
		t.Cleanup(func() { pool.Close() })
	}
	return conn
}

// kakunaPostgresServer is newTestServer on a fresh PostgreSQL database, migrated as the PDS migrates it.
func kakunaPostgresServer(t *testing.T) (*Server, string) {
	t.Helper()
	dsn := kakunaPostgresTestDatabase(t)
	s := newTestServer(t)
	s.db = db.NewDB(kakunaOpenPostgres(t, dsn))
	s.dbType = "postgres"
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, dsn
}
