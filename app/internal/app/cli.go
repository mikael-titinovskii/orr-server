package app

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

// The CLI is deliberately small: orr runs as a hosted service. Only the
// commands a deployment actually needs survive — `serve` to run it, `user` to
// create accounts, and `version` to report the build. Everything else lives in
// the dashboard.
func newRootCommand(output io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "orr",
		Short:         "orr routes OpenRouter requests through a selected provider",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(output)
	root.SetVersionTemplate("orr {{.Version}}\n")
	// No shell-completion command: the CLI is operator-only and not for
	// interactive shell use.
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(
		newServeCommand(),
		newUserCommand(output),
		newVersionCommand(output),
	)
	return root
}

func Run(args []string) error {
	root := newRootCommand(os.Stdout)
	root.SetArgs(args)
	return root.Execute()
}

// envFlags is the --env / --prefer-env-file pair every command that reads the
// dotenv configuration shares.
type envFlags struct {
	path   string
	prefer bool
}

func (e *envFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&e.path, "env", defaultEnvPath(), "path to a dotenv file")
	cmd.Flags().BoolVar(&e.prefer, "prefer-env-file", false, "prefer dotenv values over process environment variables")
	_ = cmd.MarkFlagFilename("env")
}

func newServeCommand() *cobra.Command {
	var env envFlags
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "run the routing proxy",
		Args:  noPositionalArgs("serve"),
		RunE: func(*cobra.Command, []string) error {
			cfg, err := loadConfigWithOptions(env.path, env.prefer)
			if err != nil {
				return err
			}
			return serve(cfg)
		},
	}
	env.add(cmd)
	return cmd
}

func newVersionCommand(output io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "print the version",
		Args:  noPositionalArgs("version"),
		RunE: func(*cobra.Command, []string) error {
			fmt.Fprintln(output, "orr", Version)
			return nil
		},
	}
}

func noPositionalArgs(name string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s accepts no positional arguments", name)
		}
		return nil
	}
}
