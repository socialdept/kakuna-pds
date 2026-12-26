package main

import (
	"errors"
	"io/fs"
	"os"

	"github.com/urfave/cli/v2"
)

// kakunaCheckDatabase refuses the PDS's database, named by the usual settings, when it needs something this version
// does not know, the same check the server and Cocoon's commands make before they touch it. A SQLite file that does
// not exist yet has nothing to check, and is not created.
func kakunaCheckDatabase(cmd *cli.Context) error {
	if d := kakunaSourceDatabase(cmd); d.Type != "postgres" {
		name := d.Name
		if name == "" {
			name = "cocoon.db"
		}
		if _, err := os.Stat(name); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	gdb, err := newDb(cmd)
	if err != nil {
		return err
	}
	conn, err := gdb.DB()
	if err != nil {
		return err
	}
	return conn.Close()
}
