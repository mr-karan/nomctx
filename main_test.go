package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

const testConfig = `
cluster "nomad-main" {
  address = "https://main.example"
  auth {
    method   = "oidc"
    provider = "nomad"
  }
}

cluster "kite-prod" {
  address   = "https://kite.example"
  namespace = "kite"
  region    = "blr"
  auth {
    method   = "oidc"
    provider = "nomad"
  }
}

cluster "plain" {
  address = "http://plain.example"
  token   = "it's-a-token"
}
`

// fakeNomad answers `nomad login` and `nomad namespace list` without a cluster.
const fakeNomad = `#!/bin/sh
case "$1" in
login) echo "browser prompt" >&2; printf '{"SecretID":"tok-%s","ExpirationTTL":"8h"}' "$NOMAD_ADDR" ;;
namespace) echo '[{"Name":"default"},{"Name":"kite"},{"Name":"billing"}]' ;;
esac
`

// setup gives each test its own HOME with a config, an active context of
// nomad-main, and a fake nomad on PATH.
func setup(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "nomctx")
	bin := filepath.Join(home, "bin")
	for _, d := range []string{dir, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "config.hcl"), testConfig, 0o600)
	write(t, filepath.Join(dir, "context.hcl"), "cluster = \"nomad-main\"\nnamespace = \"default\"\n", 0o644)
	write(t, filepath.Join(bin, "nomad"), fakeNomad, 0o755)

	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NOMCTX_NO_INTERACTIVE", "1")
	t.Setenv("NOMCTX_CONFIG", "")
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "NOMAD_") {
			t.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}
	return dir
}

func write(t *testing.T, path, body string, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func run(t *testing.T, argv ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := newApp()
	app.Writer, app.ErrWriter = &out, &errOut
	err := app.Run(context.Background(), append([]string{"nomctx"}, argv...))
	var ec cli.ExitCoder
	switch {
	case err == nil:
	case errors.As(err, &ec):
		code = ec.ExitCode()
		errOut.WriteString(ec.Error())
	default:
		code = exitError
		errOut.WriteString(err.Error())
	}
	return out.String(), errOut.String(), code
}

// The bug that started this: the positional cluster was ignored, login used
// the active context, and --persist after the argument was dropped.
func TestLoginPositionalClusterWithTrailingPersist(t *testing.T) {
	dir := setup(t)

	stdout, stderr, code := run(t, "login", "kite-prod", "--persist")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("--persist must not print to stdout, got %q", stdout)
	}
	ctx := read(t, filepath.Join(dir, "context.hcl"))
	if !strings.Contains(ctx, `"kite-prod"`) || !strings.Contains(ctx, `"kite"`) {
		t.Errorf("context not switched to kite-prod/kite: %s", ctx)
	}
	env := read(t, filepath.Join(dir, "kite-prod.env"))
	if !strings.Contains(env, "NOMAD_TOKEN=tok-https://kite.example") {
		t.Errorf("env file missing kite-prod token: %s", env)
	}
	if _, err := os.Stat(filepath.Join(dir, "nomad-main.env")); err == nil {
		t.Error("logged in to the active context instead of the named cluster")
	}
}

func TestLoginClusterFlagConflict(t *testing.T) {
	setup(t)
	if _, _, code := run(t, "login", "--cluster", "plain", "kite-prod"); code != exitUsage {
		t.Fatalf("exit %d, want %d", code, exitUsage)
	}
}

func TestExtraArgsRejected(t *testing.T) {
	setup(t)
	for _, argv := range [][]string{
		{"use", "plain", "extra"},
		{"login", "plain", "extra"},
		{"clusters", "extra"},
		{"current", "extra"},
		{"nosuchcommand"},
	} {
		if _, _, code := run(t, argv...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", argv, code, exitUsage)
		}
	}
}

func TestMissingArgWithoutTerminalIsUsageError(t *testing.T) {
	setup(t)
	for _, argv := range [][]string{{}, {"use"}, {"ns"}} {
		stdout, _, code := run(t, argv...)
		if code != exitUsage {
			t.Errorf("%v: exit %d, want %d", argv, code, exitUsage)
		}
		if stdout != "" {
			t.Errorf("%v: stdout must stay empty for eval, got %q", argv, stdout)
		}
	}
}

func TestUseExportsAndUnsets(t *testing.T) {
	setup(t)
	stdout, stderr, code := run(t, "use", "plain")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		"export NOMAD_ADDR='http://plain.example'\n",
		`export NOMAD_TOKEN='it'\''s-a-token'` + "\n",
		"export NOMAD_NAMESPACE='default'\n",
		"unset NOMAD_REGION\n",
		"unset NOMAD_HTTP_AUTH\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in:\n%s", want, stdout)
		}
	}
}

func TestUseUsesConfiguredNamespace(t *testing.T) {
	dir := setup(t)
	stdout, _, _ := run(t, "use", "kite-prod", "--format", "fish")
	if !strings.Contains(stdout, "set -gx NOMAD_NAMESPACE 'kite'\n") {
		t.Errorf("want configured namespace kite, got:\n%s", stdout)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "context.hcl")), `"kite"`) {
		t.Error("context namespace not set to kite")
	}
}

func TestNamespaceUpdatesContextAndEnvFile(t *testing.T) {
	dir := setup(t)
	run(t, "login", "kite-prod", "--persist")

	stdout, stderr, code := run(t, "ns", "billing")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "export NOMAD_NAMESPACE='billing'\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "kite-prod.env")), "NOMAD_NAMESPACE=billing") {
		t.Error("env file namespace not updated")
	}
	if _, _, code := run(t, "ns", "nope"); code != exitError {
		t.Errorf("unknown namespace: exit %d, want %d", code, exitError)
	}
}

func TestExecLeavesContextAlone(t *testing.T) {
	dir := setup(t)
	before := read(t, filepath.Join(dir, "context.hcl"))
	_, _, code := run(t, "exec", "plain", "--", "sh", "-c", `test "$NOMAD_ADDR" = http://plain.example && exit 3`)
	if code != 3 {
		t.Errorf("exit %d, want the command's 3", code)
	}
	if after := read(t, filepath.Join(dir, "context.hcl")); after != before {
		t.Errorf("exec changed context:\n%s", after)
	}
}

func TestResolveTokenOrder(t *testing.T) {
	dir := setup(t)
	cl := ClusterCfg{Name: "kite-prod", Address: "https://kite.example"}

	t.Setenv("NOMAD_ADDR", "https://kite.example/")
	t.Setenv("NOMAD_TOKEN", "from-shell")
	if tok, src, _ := resolveToken(cl); tok != "from-shell" || src != tokenFromShell {
		t.Errorf("got %q from %s, want shell token", tok, src)
	}

	t.Setenv("NOMAD_ADDR", "https://other.example")
	if _, src, _ := resolveToken(cl); src != tokenNone {
		t.Errorf("shell token for another address must not be used, got source %s", src)
	}

	write(t, filepath.Join(dir, "kite-prod.env"), "NOMAD_TOKEN=from-file\n", 0o600)
	if tok, src, _ := resolveToken(cl); tok != "from-file" || src != tokenFromEnvFile {
		t.Errorf("got %q from %s, want env file token", tok, src)
	}

	cl.Token = "from-config"
	if tok, src, _ := resolveToken(cl); tok != "from-config" || src != tokenFromConfig {
		t.Errorf("got %q from %s, want config token", tok, src)
	}
}

func TestAddClusterHonoursConfigFlag(t *testing.T) {
	setup(t)
	alt := filepath.Join(t.TempDir(), "alt.hcl")
	if _, stderr, code := run(t, "--config", alt, "add-cluster", "dev", "--addr", "http://127.0.0.1:4646"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(read(t, alt), `cluster "dev"`) {
		t.Error("cluster not written to --config file")
	}
	if _, _, code := run(t, "--config", alt, "add-cluster", "dev", "--addr", "http://x:1"); code != exitError {
		t.Errorf("duplicate: exit %d, want %d", code, exitError)
	}
}

func TestDuplicateClusterRejected(t *testing.T) {
	dir := setup(t)
	write(t, filepath.Join(dir, "config.hcl"), testConfig+`cluster "plain" { address = "http://dup" }`, 0o600)
	if _, _, code := run(t, "clusters"); code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
}

func TestBadFlagIsUsageErrorWithCleanStdout(t *testing.T) {
	setup(t)
	for _, argv := range [][]string{
		{"use", "plain", "--bogus"},
		{"use", "plain", "--namespace"},
		{"--bogus"},
		{"--persist", "login", "kite-prod"},
		{"use", "plain", "--format", "json"},
		{"ns", "billing", "--format", "dotenv"},
	} {
		stdout, stderr, code := run(t, argv...)
		if code != exitUsage {
			t.Errorf("%v: exit %d, want %d (stderr %q)", argv, code, exitUsage, stderr)
		}
		if stdout != "" {
			t.Errorf("%v: stdout must stay empty, got %q", argv, stdout)
		}
		if strings.Contains(stderr, "nomctx nomctx") {
			t.Errorf("%v: doubled command name in %q", argv, stderr)
		}
	}
}

func TestParseExecArgs(t *testing.T) {
	ok := []struct {
		in       []string
		cluster  string
		ns       string
		argvHead string
	}{
		{[]string{"prod", "--", "nomad", "job", "status"}, "prod", "", "nomad"},
		{[]string{"-n", "b", "prod", "--", "echo", "-n", "hi"}, "prod", "b", "echo"},
		{[]string{"prod", "--namespace=b", "--", "echo"}, "prod", "b", "echo"},
		{[]string{"prod", "--", "--", "x"}, "prod", "", "--"},
		{[]string{"prod", "--", "printf", "--generate-shell-completion"}, "prod", "", "printf"},
	}
	for _, tc := range ok {
		cl, ns, argv, _, err := parseExecArgs(tc.in)
		if err != nil || cl != tc.cluster || ns != tc.ns || argv[0] != tc.argvHead {
			t.Errorf("%v: got (%q, %q, %q, %v)", tc.in, cl, ns, argv, err)
		}
	}
	for _, in := range [][]string{
		{"prod", "echo", "-n", "hi"}, // missing --
		{"prod"},
		{"--", "echo"},
		{"prod", "--"},
		{"prod", "--bogus", "--", "echo"},
		{"prod", "-n"},
	} {
		if _, _, _, _, err := parseExecArgs(in); err == nil {
			t.Errorf("%v: want usage error", in)
		}
	}
}

func TestExecPassesFlagsThrough(t *testing.T) {
	setup(t)
	out := filepath.Join(t.TempDir(), "out")
	_, stderr, code := run(t, "exec", "kite-prod", "-n", "billing", "--",
		"sh", "-c", `printf '%s|%s|%s' "$NOMAD_ADDR" "$NOMAD_NAMESPACE" "$1" > "$0"`, out, "-n")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := read(t, out); got != "https://kite.example|billing|-n" {
		t.Errorf("got %q", got)
	}
}

func TestQuotingRoundTrips(t *testing.T) {
	values := []string{`plain`, `it's`, `back\slash\`, `a\\b`, `p'a\ss`, `$(rm -rf ~)`, "sp ace"}
	shells := map[string]func(string) string{
		"sh":   func(v string) string { return "X=" + shellQuote(v) + "; printf '%s' \"$X\"" },
		"fish": func(v string) string { return "set X " + fishQuote(v) + "; printf '%s' \"$X\"" },
	}
	for sh, script := range shells {
		if _, err := exec.LookPath(sh); err != nil {
			t.Logf("%s not installed; skipping", sh)
			continue
		}
		for _, v := range values {
			out, err := exec.Command(sh, "-c", script(v)).Output()
			if err != nil || string(out) != v {
				t.Errorf("%s: %q round-tripped to %q (err %v)", sh, v, out, err)
			}
		}
	}
}
