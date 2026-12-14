package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"
)

// Version of the build. This is injected at build-time.
var buildString = "unknown"

const rootDescription = `nomctx switches the nomad CLI between clusters and namespaces defined in
~/.config/nomctx/config.hcl. Switching commands print shell exports on stdout
for eval, and save the active context in ~/.config/nomctx/context.hcl.

Commands that only read (clusters, namespaces, current, env, exec) never change
the active context. Status messages go to stderr; stdout carries only exports,
lists or JSON.

EXAMPLES:
   eval "$(nomctx use prod)"              switch this shell to cluster prod
   nomctx use prod -f fish | source       same, in fish
   eval "$(nomctx ns billing)"            switch namespace on the active cluster
   nomctx login prod --persist            SSO login, save token to prod.env
   nomctx exec prod -- nomad job status   run one command against prod
   nomctx clusters --json                 list clusters for scripts and agents
   nomctx current --json                  show the active context

TOKENS:
   The token for a cluster is the first of: 'token' in config.hcl, NOMAD_TOKEN
   in ~/.config/nomctx/<cluster>.env (written by --persist), or NOMAD_TOKEN in
   the environment when NOMAD_ADDR matches the cluster's address.

INTERACTIVE:
   'nomctx', 'nomctx use' and 'nomctx ns' without an argument open an fzf
   picker, but only when stdin and stderr are terminals and fzf is installed.
   Set NOMCTX_NO_INTERACTIVE=1 to disable it. Otherwise they exit with code 2.

EXIT CODES:
   0 success, 1 error, 2 usage error. 'exec' exits with the command's code.`

func formatFlag(usage string) *cli.StringFlag {
	return &cli.StringFlag{Name: "format", Aliases: []string{"f"}, Value: formatShell, Usage: usage}
}

var (
	persistFlag = &cli.BoolFlag{
		Name:  "persist",
		Usage: "write variables to ~/.config/nomctx/<cluster>.env instead of printing them",
	}
	namespaceFlag = &cli.StringFlag{
		Name:    "namespace",
		Aliases: []string{"n"},
		Usage:   "namespace (default: the cluster's configured namespace, else \"default\")",
	}
	jsonFlag = &cli.BoolFlag{Name: "json", Usage: "print JSON"}
)

func newApp() *cli.Command {
	app := &cli.Command{
		Name:            "nomctx",
		Usage:           "switch between Nomad clusters and namespaces",
		UsageText:       "nomctx [--config PATH] COMMAND [ARGS] [FLAGS]",
		Description:     rootDescription,
		Version:         buildString,
		HideHelpCommand: true,
		Suggest:         true,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "config",
				Value:       defaultConfigPath(),
				DefaultText: "~/.config/nomctx/config.hcl",
				Sources:     cli.EnvVars("NOMCTX_CONFIG"),
				Usage:       "config file",
			},
		},
		Action: cmdRoot,
		Commands: []*cli.Command{
			{
				Name:      "use",
				Aliases:   []string{"set-cluster", "switch-cluster"},
				Usage:     "Make CLUSTER the active context and print its exports",
				UsageText: "nomctx use [CLUSTER] [--namespace NS] [--persist] [--format shell|fish]",
				Description: `Saves CLUSTER (and its namespace) as the active context and prints shell
exports for every NOMAD_* variable nomctx manages, with unset for the ones this
cluster does not define. With --persist, writes them to <cluster>.env instead
and prints nothing on stdout.

   eval "$(nomctx use prod)"
   nomctx use prod --format fish | source
   nomctx use prod --namespace billing --persist`,
				Flags:  []cli.Flag{namespaceFlag, persistFlag, formatFlag("shell or fish")},
				Action: cmdUse,
			},
			{
				Name:      "ns",
				Aliases:   []string{"set-namespace", "switch-namespace"},
				Usage:     "Switch the active context's namespace",
				UsageText: "nomctx ns [NAMESPACE] [--format shell|fish]",
				Description: `Checks that NAMESPACE exists on the active cluster, saves it in the
context and in <cluster>.env if that file exists, and prints the export.

   eval "$(nomctx ns billing)"`,
				Flags:  []cli.Flag{formatFlag("shell or fish")},
				Action: cmdNamespace,
			},
			{
				Name:      "login",
				Usage:     "Log in to CLUSTER with SSO and make it the active context",
				UsageText: "nomctx login [CLUSTER] [--persist] [--format shell|fish]",
				Description: `Runs 'nomad login' with the auth method from the cluster's auth block,
which opens a browser. Then behaves like 'nomctx use CLUSTER' with the new
token. Without CLUSTER, logs in to the active context's cluster.

   nomctx login prod --persist     save the token to prod.env
   eval "$(nomctx login prod)"     export the token in this shell`,
				Flags: []cli.Flag{
					persistFlag,
					formatFlag("shell or fish"),
					&cli.StringFlag{Name: "cluster", Usage: "same as the CLUSTER argument", Hidden: true},
				},
				Action: cmdLogin,
			},
			{
				Name:      "clusters",
				Aliases:   []string{"list-clusters"},
				Usage:     "List configured clusters",
				UsageText: "nomctx clusters [--json]",
				Description: `Prints one cluster name per line. --json adds address, namespace, region,
auth method and whether each is active. Tokens are never included.`,
				Flags:  []cli.Flag{jsonFlag},
				Action: cmdClusters,
			},
			{
				Name:        "namespaces",
				Aliases:     []string{"list-namespaces"},
				Usage:       "List namespaces on CLUSTER (default: the active cluster)",
				UsageText:   "nomctx namespaces [CLUSTER] [--json]",
				Description: `Queries the cluster with its own address and token, not this shell's NOMAD_* variables.`,
				Flags:       []cli.Flag{jsonFlag},
				Action:      cmdNamespaces,
			},
			{
				Name:      "current",
				Aliases:   []string{"current-context"},
				Usage:     "Show the active cluster and namespace",
				UsageText: "nomctx current [--json]",
				Description: `--json adds the address, where the token comes from (config, env-file,
shell or none) and whether this shell's NOMAD_* variables match.`,
				Flags:  []cli.Flag{jsonFlag},
				Action: cmdCurrent,
			},
			{
				Name:      "env",
				Usage:     "Print variables for CLUSTER without changing the active context",
				UsageText: "nomctx env [CLUSTER] [--namespace NS] [--format shell|fish|dotenv|json]",
				Description: `Without CLUSTER, prints the active context's variables, which is how to
sync a shell after another shell switched: eval "$(nomctx env)".
The output includes the token.`,
				Flags:  []cli.Flag{namespaceFlag, formatFlag("shell, fish, dotenv or json")},
				Action: cmdEnv,
			},
			{
				Name:      "exec",
				Usage:     "Run a command against CLUSTER without changing the active context",
				UsageText: "nomctx exec [--namespace NS] CLUSTER [--namespace NS] -- COMMAND [ARGS...]",
				Description: `Runs COMMAND with this shell's NOMAD_* variables replaced by CLUSTER's.
The -- is required; everything after it goes to COMMAND untouched. Exits
with COMMAND's exit code.

   nomctx exec prod -- nomad job status
   nomctx exec prod -n billing -- nomad job status -json api

   --namespace NS, -n NS  namespace (default: the cluster's configured
                          namespace, else "default")`,
				SkipFlagParsing: true,
				Action:          cmdExec,
			},
			{
				Name:      "add-cluster",
				Usage:     "Add a cluster to the config file",
				UsageText: "nomctx add-cluster NAME --addr URL [--token T] [--namespace NS] [--region R] [--auth-method M] ...",
				Description: `Appends a cluster block to the --config file, creating it if needed.

   nomctx add-cluster dev --addr http://127.0.0.1:4646
   nomctx add-cluster prod --addr https://nomad.example.com --auth-method oidc`,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "addr", Usage: "cluster address, e.g. https://nomad.example.com:4646"},
					&cli.StringFlag{Name: "token", Usage: "ACL token"},
					&cli.StringFlag{Name: "namespace", Usage: "default namespace"},
					&cli.StringFlag{Name: "region", Usage: "region"},
					&cli.StringFlag{Name: "http-auth", Usage: "HTTP basic auth as user:pass"},
					&cli.StringFlag{Name: "cacert", Usage: "path to CA certificate"},
					&cli.StringFlag{Name: "client-cert", Usage: "path to client certificate"},
					&cli.StringFlag{Name: "client-key", Usage: "path to client key"},
					&cli.StringFlag{Name: "auth-method", Usage: "nomad ACL auth method for 'nomctx login'"},
					&cli.StringFlag{Name: "cluster", Usage: "same as the NAME argument", Hidden: true},
				},
				Action: cmdAddCluster,
			},
		},
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
	}
	setUsageErrorHandler(app)
	return app
}

// setUsageErrorHandler makes bad flags a usage error (exit 2, message on
// stderr, stdout untouched) on every command. urfave/cli does not inherit
// OnUsageError, and its default prints help to stdout.
func setUsageErrorHandler(c *cli.Command) {
	c.OnUsageError = func(_ context.Context, c *cli.Command, err error, _ bool) error {
		return usageErr("%v; see '%s --help'", err, c.FullName())
	}
	for _, sub := range c.Commands {
		setUsageErrorHandler(sub)
	}
}

func main() {
	err := newApp().Run(context.Background(), os.Args)
	if err == nil {
		return
	}
	var ec cli.ExitCoder
	if errors.As(err, &ec) {
		if msg := ec.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}
		os.Exit(ec.ExitCode())
	}
	fmt.Fprintf(os.Stderr, "nomctx: %v\n", err)
	os.Exit(exitError)
}
