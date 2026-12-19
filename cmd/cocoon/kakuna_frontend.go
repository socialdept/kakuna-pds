package main

import (
	"errors"
	"fmt"

	"github.com/haileyok/cocoon/server"
	"github.com/urfave/cli/v2"
)

// kakunaFrontendCommand checks a frontend's build with the checks the PDS runs before serving it, and prints the
// contract version this build of kakuna speaks.
var kakunaFrontendCommand = &cli.Command{
	Name:  "frontend",
	Usage: "check a frontend's build, or print the frontend contract version",
	Subcommands: []*cli.Command{
		{
			Name:      "check",
			Usage:     "run the checks the PDS runs before serving a frontend, and exit non-zero with every reason it would be refused",
			ArgsUsage: "<dir>",
			Action: func(cmd *cli.Context) error {
				if cmd.NArg() != 1 {
					return errors.New("name the frontend's folder: cocoon frontend check <dir>")
				}
				warnings, err := server.KakunaCheckFrontend(cmd.Args().First())
				for _, w := range warnings {
					fmt.Fprintln(cmd.App.Writer, "warning: "+w)
				}
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.App.Writer, "%s passes every check for contract %d\n", cmd.Args().First(), server.KakunaFrontendContract)
				return nil
			},
		},
		{
			Name:  "contract",
			Usage: "print the frontend contract version this build speaks",
			Action: func(cmd *cli.Context) error {
				fmt.Fprintln(cmd.App.Writer, server.KakunaFrontendContract)
				return nil
			},
		},
	},
}
