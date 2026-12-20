package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/haileyok/cocoon/server"
	"github.com/urfave/cli/v2"
)

// kakunaFrontendCommand checks a frontend's build with the checks the PDS runs before serving it, previews its pages
// with sample data, and prints the contract version this build of kakuna speaks.
var kakunaFrontendCommand = &cli.Command{
	Name:  "frontend",
	Usage: "check or preview a frontend's build, or print the frontend contract version",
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
			Name:      "preview",
			Usage:     "serve a frontend's build with sample accounts and an in-memory API, to see every page without a PDS",
			ArgsUsage: "<dir>",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "addr", Value: "127.0.0.1:0", Usage: "address to listen on, a free port by default"},
				&cli.BoolFlag{Name: "trust-proxy", Usage: "take the page's address from X-Forwarded-Proto and X-Forwarded-Host"},
				&cli.StringSliceFlag{Name: "handle-domains", EnvVars: []string{"COCOON_HANDLE_DOMAINS"},
					Usage: "handle domains the multi-domain sign-up offers, each starting with a dot"},
				&cli.BoolFlag{Name: "sealed",
					Usage: "limit images and forms to the preview, block leaving for another site, and report every attempt"},
				&cli.BoolFlag{Name: "no-toasts", Usage: "serve the pages without the toasts for emailed codes, exactly as the server writes them"},
			},
			Action: func(cmd *cli.Context) error {
				if cmd.NArg() != 1 {
					return errors.New("name the frontend's folder: cocoon frontend preview <dir>")
				}
				handler, warnings, err := server.NewKakunaFrontendPreview(server.KakunaFrontendPreviewOptions{
					Dir:           cmd.Args().First(),
					TrustProxy:    cmd.Bool("trust-proxy"),
					Getenv:        os.Getenv,
					NoToasts:      cmd.Bool("no-toasts"),
					Sealed:        cmd.Bool("sealed"),
					HandleDomains: cmd.StringSlice("handle-domains"),
				})
				for _, w := range warnings {
					fmt.Fprintln(cmd.App.Writer, "warning: "+w)
				}
				if err != nil {
					return err
				}
				ln, err := net.Listen("tcp", cmd.String("addr"))
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.App.Writer, "Previewing %s at http://%s\n", cmd.Args().First(), ln.Addr())
				srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
				ctx, stop := signal.NotifyContext(cmd.Context, os.Interrupt, syscall.SIGTERM)
				defer stop()
				go func() {
					<-ctx.Done()
					shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = srv.Shutdown(shutdown)
				}()
				if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
					return err
				}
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
