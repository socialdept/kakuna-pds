package main

import (
	"log/slog"
	"os"

	"github.com/haileyok/cocoon/server"
	"github.com/urfave/cli/v2"
)

// kakunaMoveDatabase copies the PDS's database, named by the usual settings, into an empty one of either type.
var kakunaMoveDatabase = &cli.Command{
	Name:  "move-database",
	Usage: "copy the database into an empty SQLite or PostgreSQL database, with the PDS stopped",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "to-db-type", Usage: "the target's type, sqlite or postgres", Required: true},
		&cli.StringFlag{Name: "to-db-name", Usage: "the target SQLite file"},
		&cli.StringFlag{Name: "to-database-url", Usage: "the target PostgreSQL connection string"},
		&cli.StringSliceFlag{Name: "leave-out", Usage: "a table not to copy, for one the PDS does not create"},
	},
	Action: func(cmd *cli.Context) error {
		if err := kakunaCheckDatabase(cmd); err != nil {
			return err
		}
		from := server.KakunaDatabase{Type: cmd.String("db-type"), Name: cmd.String("db-name"), URL: cmd.String("database-url")}
		if from.Type == "" {
			from.Type = "sqlite"
		}
		to := server.KakunaDatabase{Type: cmd.String("to-db-type"), Name: cmd.String("to-db-name"), URL: cmd.String("to-database-url")}
		logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
		return server.KakunaMoveDatabase(cmd.Context, from, to, cmd.StringSlice("leave-out"), logger, os.Stdout)
	},
}
