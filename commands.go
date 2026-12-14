package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/urfave/cli/v3"
)

// Exit codes.
const (
	exitError = 1
	exitUsage = 2
)

func usageErr(format string, a ...any) error {
	return cli.Exit("nomctx: "+fmt.Sprintf(format, a...), exitUsage)
}

// notef prints a status line on stderr. stdout is reserved for eval-able
// or machine-readable output.
func notef(c *cli.Command, format string, a ...any) {
	fmt.Fprintf(c.Root().ErrWriter, "nomctx: "+format+"\n", a...)
}

// args returns the positional arguments, failing if there are more than max.
// Nothing is ever silently ignored.
func args(c *cli.Command, max int) ([]string, error) {
	a := c.Args().Slice()
	if len(a) > max {
		return nil, usageErr("%s: unexpected argument(s) %q; see 'nomctx %s --help'",
			c.Name, a[max:], c.Name)
	}
	return a, nil
}

// configPath returns --config, treating an empty value (e.g. NOMCTX_CONFIG="")
// as unset.
func configPath(c *cli.Command) string {
	if p := c.String("config"); p != "" {
		return p
	}
	return defaultConfigPath()
}

func cfgFrom(c *cli.Command) (Config, error) {
	return loadConfig(configPath(c))
}

// activeContext returns the saved context or a hint on how to set one.
func activeContext() (ContextCfg, error) {
	ctx, ok, err := loadContext()
	if err != nil {
		return ctx, err
	}
	if !ok || ctx.Cluster == "" {
		return ctx, errors.New("no active cluster; run 'nomctx use CLUSTER' first")
	}
	return ctx, nil
}

// pickCluster resolves the CLUSTER argument, falling back to an fzf picker
// on a terminal.
func pickCluster(c *cli.Command, cfg Config, a []string) (ClusterCfg, error) {
	if len(a) > 0 {
		return cfg.lookup(a[0])
	}
	if !canPrompt() {
		return ClusterCfg{}, usageErr("%s: CLUSTER is required (interactive picker needs a terminal and fzf); clusters: %v",
			c.Name, cfg.clusterNames())
	}
	name, err := pick("cluster", cfg.clusterNames())
	if err != nil {
		return ClusterCfg{}, err
	}
	return cfg.lookup(name)
}

func namespaceFor(flag string, cl ClusterCfg) string {
	switch {
	case flag != "":
		return flag
	case cl.Namespace != "":
		return cl.Namespace
	default:
		return defaultNamespace
	}
}

// switchTo makes cl the active context and emits its variables: as shell
// exports on stdout, or into <cluster>.env when persist is set.
func switchTo(c *cli.Command, cl ClusterCfg, ns, token string, persist bool) error {
	format := c.String("format")
	if err := validShellFormat(format); err != nil {
		return usageErr("%v", err)
	}
	env := buildEnv(cl, ns, token)

	if err := saveContext(ContextCfg{Cluster: cl.Name, Namespace: ns}); err != nil {
		return fmt.Errorf("saving context: %w", err)
	}

	if persist {
		path, err := envFilePath(cl.Name)
		if err != nil {
			return err
		}
		if err := writeEnvFile(path, env); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		notef(c, "active context: %s (%s), namespace %s; wrote %s", cl.Name, cl.Address, ns, path)
		return nil
	}

	notef(c, "active context: %s (%s), namespace %s", cl.Name, cl.Address, ns)
	return env.write(c.Root().Writer, format)
}

func cmdUse(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	cl, err := pickCluster(c, cfg, a)
	if err != nil {
		return err
	}
	token, _, err := resolveToken(cl)
	if err != nil {
		return err
	}
	return switchTo(c, cl, namespaceFor(c.String("namespace"), cl), token, c.Bool("persist"))
}

func cmdLogin(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	if err := validShellFormat(c.String("format")); err != nil {
		return usageErr("%v", err)
	}
	name := c.String("cluster")
	if len(a) == 1 {
		if name != "" && name != a[0] {
			return usageErr("login: --cluster=%s conflicts with argument %s", name, a[0])
		}
		name = a[0]
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	if name == "" {
		ctx, err := activeContext()
		if err != nil {
			return usageErr("login: CLUSTER is required (%v)", err)
		}
		name = ctx.Cluster
		notef(c, "no cluster given; logging in to active context %s", name)
	}
	cl, err := cfg.lookup(name)
	if err != nil {
		return err
	}
	if cl.Auth == nil {
		return fmt.Errorf("cluster %q has no auth block; add one or set token in the config", cl.Name)
	}
	if cl.Auth.Provider != "nomad" {
		return fmt.Errorf("cluster %q: unsupported auth provider %q (only \"nomad\")", cl.Name, cl.Auth.Provider)
	}

	notef(c, "logging in to %s (%s) with method %s", cl.Name, cl.Address, cl.Auth.Method)
	res, err := nomadLogin(cl)
	if err != nil {
		return err
	}
	if res.ExpirationTTL != "" {
		notef(c, "token expires in %s", res.ExpirationTTL)
	}
	return switchTo(c, cl, namespaceFor("", cl), res.SecretID, c.Bool("persist"))
}

func cmdNamespace(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	format := c.String("format")
	if err := validShellFormat(format); err != nil {
		return usageErr("%v", err)
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	ctx, err := activeContext()
	if err != nil {
		return err
	}
	cl, err := cfg.lookup(ctx.Cluster)
	if err != nil {
		return err
	}
	token, _, err := resolveToken(cl)
	if err != nil {
		return err
	}
	namespaces, err := listNamespaces(buildEnv(cl, "", token))
	if err != nil {
		return err
	}

	var ns string
	switch {
	case len(a) == 1:
		ns = a[0]
	case canPrompt():
		if ns, err = pick("namespace", namespaces); err != nil {
			return err
		}
	default:
		return usageErr("%s: NAMESPACE is required (interactive picker needs a terminal and fzf); namespaces on %s: %v",
			c.Name, cl.Name, namespaces)
	}
	if !contains(namespaces, ns) {
		return fmt.Errorf("namespace %q does not exist on %s; available: %v", ns, cl.Name, namespaces)
	}

	ctx.Namespace = ns
	if err := saveContext(ctx); err != nil {
		return fmt.Errorf("saving context: %w", err)
	}
	if err := updatePersistedNamespace(cl.Name, ns); err != nil {
		return err
	}
	notef(c, "active context: %s, namespace %s", cl.Name, ns)
	if format == formatFish {
		fmt.Fprintf(c.Root().Writer, "set -gx NOMAD_NAMESPACE %s\n", fishQuote(ns))
	} else {
		fmt.Fprintf(c.Root().Writer, "export NOMAD_NAMESPACE=%s\n", shellQuote(ns))
	}
	return nil
}

// updatePersistedNamespace rewrites NOMAD_NAMESPACE in <cluster>.env if
// that file exists.
func updatePersistedNamespace(cluster, ns string) error {
	path, err := envFilePath(cluster)
	if err != nil {
		return err
	}
	saved, err := readEnvFile(path)
	if err != nil || len(saved) == 0 {
		return err
	}
	saved["NOMAD_NAMESPACE"] = ns
	return writeEnvFile(path, Env{vals: saved})
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

type clusterInfo struct {
	Name       string `json:"name"`
	Address    string `json:"address"`
	Namespace  string `json:"namespace"`
	Region     string `json:"region,omitempty"`
	AuthMethod string `json:"auth_method,omitempty"`
	Active     bool   `json:"active"`
}

func cmdClusters(_ context.Context, c *cli.Command) error {
	if _, err := args(c, 0); err != nil {
		return err
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	w := c.Root().Writer
	if !c.Bool("json") {
		for _, n := range cfg.clusterNames() {
			fmt.Fprintln(w, n)
		}
		return nil
	}
	ctx, _, err := loadContext()
	if err != nil {
		return err
	}
	out := make([]clusterInfo, 0, len(cfg.Clusters))
	for _, cl := range cfg.Clusters {
		info := clusterInfo{
			Name:      cl.Name,
			Address:   cl.Address,
			Namespace: namespaceFor("", cl),
			Region:    cl.Region,
			Active:    cl.Name == ctx.Cluster,
		}
		if cl.Auth != nil {
			info.AuthMethod = cl.Auth.Method
		}
		out = append(out, info)
	}
	return writeJSON(w, out)
}

func cmdNamespaces(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	name := ""
	if len(a) == 1 {
		name = a[0]
	} else {
		ctx, err := activeContext()
		if err != nil {
			return err
		}
		name = ctx.Cluster
	}
	cl, err := cfg.lookup(name)
	if err != nil {
		return err
	}
	token, _, err := resolveToken(cl)
	if err != nil {
		return err
	}
	namespaces, err := listNamespaces(buildEnv(cl, "", token))
	if err != nil {
		return err
	}
	if c.Bool("json") {
		return writeJSON(c.Root().Writer, namespaces)
	}
	for _, ns := range namespaces {
		fmt.Fprintln(c.Root().Writer, ns)
	}
	return nil
}

type currentInfo struct {
	Cluster     string `json:"cluster"`
	Namespace   string `json:"namespace"`
	Address     string `json:"address"`
	TokenSource string `json:"token_source"`
	ShellAddr   string `json:"shell_addr"`
	ShellInSync bool   `json:"shell_in_sync"`
}

func cmdCurrent(_ context.Context, c *cli.Command) error {
	if _, err := args(c, 0); err != nil {
		return err
	}
	ctx, err := activeContext()
	if err != nil {
		return err
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	cl, err := cfg.lookup(ctx.Cluster)
	if err != nil {
		return err
	}
	_, src, err := resolveToken(cl)
	if err != nil {
		return err
	}
	info := currentInfo{
		Cluster:     ctx.Cluster,
		Namespace:   ctx.Namespace,
		Address:     cl.Address,
		TokenSource: src,
		ShellAddr:   os.Getenv("NOMAD_ADDR"),
	}
	info.ShellInSync = sameAddr(info.ShellAddr, cl.Address) && os.Getenv("NOMAD_NAMESPACE") == ctx.Namespace

	if c.Bool("json") {
		return writeJSON(c.Root().Writer, info)
	}
	fmt.Fprintf(c.Root().Writer, "Cluster: %s\nNamespace: %s\nAddress: %s\n", info.Cluster, info.Namespace, info.Address)
	if !info.ShellInSync {
		notef(c, "this shell's NOMAD_* variables do not match the active context; run: eval \"$(nomctx env)\"")
	}
	return nil
}

// resolveTarget picks the cluster and namespace for env/exec: an explicit
// CLUSTER uses its configured namespace; no CLUSTER uses the active context.
// --namespace overrides either.
func resolveTarget(cfg Config, name, nsFlag string) (ClusterCfg, string, error) {
	if name != "" {
		cl, err := cfg.lookup(name)
		return cl, namespaceFor(nsFlag, cl), err
	}
	ctx, err := activeContext()
	if err != nil {
		return ClusterCfg{}, "", err
	}
	cl, err := cfg.lookup(ctx.Cluster)
	if err != nil {
		return cl, "", err
	}
	ns := ctx.Namespace
	if nsFlag != "" {
		ns = nsFlag
	}
	if ns == "" {
		ns = namespaceFor("", cl)
	}
	return cl, ns, nil
}

func cmdEnv(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	format := c.String("format")
	if err := validFormat(format); err != nil {
		return usageErr("%v", err)
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	name := ""
	if len(a) == 1 {
		name = a[0]
	}
	cl, ns, err := resolveTarget(cfg, name, c.String("namespace"))
	if err != nil {
		return err
	}
	token, _, err := resolveToken(cl)
	if err != nil {
		return err
	}
	return buildEnv(cl, ns, token).write(c.Root().Writer, format)
}

const execUsage = "usage: nomctx exec [--namespace NS] CLUSTER -- COMMAND [ARGS...]"

// parseExecArgs parses exec's raw arguments. urfave/cli flag parsing is off
// for exec, so nothing after -- can be mistaken for a nomctx flag.
func parseExecArgs(raw []string) (cluster, ns string, argv []string, help bool, err error) {
	for i := 0; i < len(raw); i++ {
		a := raw[i]
		switch {
		case a == "--":
			argv = raw[i+1:]
			if cluster == "" {
				return "", "", nil, false, usageErr("exec: CLUSTER is required; %s", execUsage)
			}
			if len(argv) == 0 {
				return "", "", nil, false, usageErr("exec: COMMAND is required after --; %s", execUsage)
			}
			return cluster, ns, argv, false, nil
		case a == "-h" || a == "--help":
			return "", "", nil, true, nil
		case a == "-n" || a == "--namespace" || a == "-namespace":
			if i+1 >= len(raw) {
				return "", "", nil, false, usageErr("exec: %s needs a value; %s", a, execUsage)
			}
			i++
			ns = raw[i]
		case strings.HasPrefix(a, "--namespace=") || strings.HasPrefix(a, "-n="):
			_, ns, _ = strings.Cut(a, "=")
		case strings.HasPrefix(a, "-"):
			return "", "", nil, false, usageErr("exec: unknown flag %s; %s", a, execUsage)
		case cluster == "":
			cluster = a
		default:
			return "", "", nil, false, usageErr("exec: put -- before the command, e.g. nomctx exec %s -- %s", cluster, strings.Join(raw[i:], " "))
		}
	}
	return "", "", nil, false, usageErr("exec: missing --; %s", execUsage)
}

func cmdExec(_ context.Context, c *cli.Command) error {
	name, ns, argv, help, err := parseExecArgs(c.Args().Slice())
	if err != nil {
		return err
	}
	if help {
		return cli.ShowSubcommandHelp(c)
	}
	cfg, err := cfgFrom(c)
	if err != nil {
		return err
	}
	cl, ns, err := resolveTarget(cfg, name, ns)
	if err != nil {
		return err
	}
	token, _, err := resolveToken(cl)
	if err != nil {
		return err
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = buildEnv(cl, ns, token).processEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return cli.Exit("", ee.ExitCode())
		}
		return fmt.Errorf("exec %s: %w", argv[0], err)
	}
	return nil
}

func cmdAddCluster(_ context.Context, c *cli.Command) error {
	a, err := args(c, 1)
	if err != nil {
		return err
	}
	name := c.String("cluster")
	if len(a) == 1 {
		if name != "" && name != a[0] {
			return usageErr("add-cluster: --cluster=%s conflicts with argument %s", name, a[0])
		}
		name = a[0]
	}
	if name == "" {
		return usageErr("add-cluster: NAME is required")
	}
	addr := c.String("addr")
	if addr == "" {
		return usageErr("add-cluster: --addr is required")
	}
	if !strings.Contains(addr, "://") {
		return usageErr("add-cluster: --addr must include a scheme, e.g. https://%s", addr)
	}
	cl := ClusterCfg{
		Name:       name,
		Address:    addr,
		Token:      c.String("token"),
		Namespace:  c.String("namespace"),
		Region:     c.String("region"),
		HTTPAuth:   c.String("http-auth"),
		CACert:     c.String("cacert"),
		ClientCert: c.String("client-cert"),
		ClientKey:  c.String("client-key"),
	}
	if m := c.String("auth-method"); m != "" {
		cl.Auth = &AuthCfg{Method: m, Provider: "nomad"}
	}
	path := configPath(c)
	if err := appendCluster(path, cl); err != nil {
		return err
	}
	notef(c, "added cluster %s to %s", name, path)
	return nil
}

// cmdRoot runs the cluster picker on a terminal and prints help otherwise.
func cmdRoot(ctx context.Context, c *cli.Command) error {
	if c.Args().Len() > 0 {
		return usageErr("unknown command %q; run 'nomctx --help'", c.Args().First())
	}
	if !canPrompt() {
		c.Writer = c.ErrWriter
		_ = cli.ShowRootCommandHelp(c)
		return cli.Exit("", exitUsage)
	}
	return cmdUse(ctx, c)
}
