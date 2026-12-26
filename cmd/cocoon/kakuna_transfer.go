package main

import (
	"errors"
	"log/slog"
	"os"

	"github.com/haileyok/cocoon/server"
	"github.com/urfave/cli/v2"
)

// kakunaSourceDatabase is the PDS's database, named by the usual settings.
func kakunaSourceDatabase(cmd *cli.Context) server.KakunaDatabase {
	d := server.KakunaDatabase{Type: cmd.String("db-type"), Name: cmd.String("db-name"), URL: cmd.String("database-url")}
	if d.Type == "" {
		d.Type = "sqlite"
	}
	return d
}

// kakunaExport writes the PDS's data as a reference PDS data directory.
var kakunaExport = &cli.Command{
	Name:  "export",
	Usage: "write the PDS's data as a reference PDS data directory, with the PDS stopped",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "out", Usage: "the data directory to write, empty or missing"},
		&cli.BoolFlag{Name: "dry-run", Usage: "only print what the export would write and leave out"},
	},
	Action: func(cmd *cli.Context) error {
		if err := kakunaCheckDatabase(cmd); err != nil {
			return err
		}
		if cmd.String("out") == "" && !cmd.Bool("dry-run") {
			return errors.New("name the data directory to write with --out")
		}
		return server.KakunaExportReference(cmd.Context, server.KakunaReferenceExport{
			From:            kakunaSourceDatabase(cmd),
			Out:             cmd.String("out"),
			DryRun:          cmd.Bool("dry-run"),
			Hostname:        cmd.String("hostname"),
			ServiceDid:      cmd.String("did"),
			HandleDomains:   cmd.StringSlice("handle-domains"),
			AdminPassword:   cmd.String("admin-password"),
			RotationKeyPath: cmd.String("rotation-key-path"),
			PlcURL:          cmd.String("plc-url"),
			ContactEmail:    cmd.String("contact-email"),
			Relays:          cmd.StringSlice("relays"),
			RequireInvite:   cmd.Bool("require-invite"),
			S3: &server.S3Config{
				BlobstoreEnabled: cmd.Bool("s3-blobstore-enabled"),
				Region:           cmd.String("s3-region"),
				Bucket:           cmd.String("s3-bucket"),
				Endpoint:         cmd.String("s3-endpoint"),
				AccessKey:        cmd.String("s3-access-key"),
				SecretKey:        cmd.String("s3-secret-key"),
			},
		}, os.Stdout)
	},
}

// kakunaImport reads a reference PDS data directory or a kakuna backup into the PDS's database, which must be empty.
var kakunaImport = &cli.Command{
	Name:  "import",
	Usage: "read a reference PDS data directory or a kakuna backup zip into the PDS's empty database, with the PDS stopped",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "from", Usage: "the reference PDS's data directory, or a kakuna backup zip", Required: true},
		&cli.StringFlag{Name: "password", Usage: "the password of an encrypted backup", EnvVars: []string{"KAKUNA_BACKUP_PASSWORD"}},
	},
	Action: func(cmd *cli.Context) error {
		if err := kakunaCheckDatabase(cmd); err != nil {
			return err
		}
		logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
		from := cmd.String("from")
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return server.KakunaImportReference(cmd.Context, from, kakunaSourceDatabase(cmd), logger, os.Stdout)
		}
		return server.KakunaRestoreBackup(cmd.Context, server.KakunaBackupRestore{
			Zip:             from,
			Password:        cmd.String("password"),
			To:              kakunaSourceDatabase(cmd),
			RotationKeyPath: cmd.String("rotation-key-path"),
			JwkPath:         cmd.String("jwk-path"),
		}, logger, os.Stdout)
	},
}

// kakunaBackup writes a backup zip of the PDS to a file, while it runs or stopped.
var kakunaBackup = &cli.Command{
	Name:  "backup",
	Usage: "write a backup zip of the database and key files, the same one the timed backup uploads",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "out", Usage: "the zip file to write", Required: true},
		&cli.StringFlag{Name: "password", Usage: "encrypt the zip with this password", EnvVars: []string{"KAKUNA_BACKUP_PASSWORD"}},
	},
	Action: func(cmd *cli.Context) error {
		if err := kakunaCheckDatabase(cmd); err != nil {
			return err
		}
		settings := map[string]string{
			"COCOON_ROTATION_KEY_PATH": cmd.String("rotation-key-path"),
			"COCOON_JWK_PATH":          cmd.String("jwk-path"),
			"KAKUNA_BACKUP_PASSWORD":   cmd.String("password"),
			"KAKUNA_ROTATION_KEY_HEX":  os.Getenv("KAKUNA_ROTATION_KEY_HEX"),
			"KAKUNA_JWK":               os.Getenv("KAKUNA_JWK"),
		}
		getenv := func(k string) string { return settings[k] }
		return server.KakunaBackupToFile(cmd.Context, kakunaSourceDatabase(cmd), getenv, cmd.String("out"), os.Stdout)
	},
}
