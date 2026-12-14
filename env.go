package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// managedVars are the variables nomctx sets. Shell output unsets the ones a
// cluster does not define, so nothing leaks over from the previous cluster.
var managedVars = []string{
	"NOMAD_ADDR",
	"NOMAD_TOKEN",
	"NOMAD_NAMESPACE",
	"NOMAD_REGION",
	"NOMAD_HTTP_AUTH",
	"NOMAD_CACERT",
	"NOMAD_CLIENT_CERT",
	"NOMAD_CLIENT_KEY",
}

// Env is an ordered set of NOMAD_* variables for one cluster.
type Env struct {
	vals map[string]string
}

func (e Env) Get(k string) string { return e.vals[k] }

// set ignores empty values so an unset field never exports "".
func (e *Env) set(k, v string) {
	if e.vals == nil {
		e.vals = map[string]string{}
	}
	if v != "" {
		e.vals[k] = v
	}
}

// Token sources, reported by `current --json` and `env --json`.
const (
	tokenFromConfig  = "config"
	tokenFromEnvFile = "env-file"
	tokenFromShell   = "shell"
	tokenNone        = "none"
)

// resolveToken picks the ACL token for cl, first match wins:
//  1. `token` in config.hcl
//  2. NOMAD_TOKEN in ~/.config/nomctx/<cluster>.env (written by --persist)
//  3. NOMAD_TOKEN in the environment, only if NOMAD_ADDR matches cl.Address
func resolveToken(cl ClusterCfg) (token, source string, err error) {
	if cl.Token != "" {
		return cl.Token, tokenFromConfig, nil
	}
	path, err := envFilePath(cl.Name)
	if err != nil {
		return "", "", err
	}
	saved, err := readEnvFile(path)
	if err != nil {
		return "", "", err
	}
	if t := saved["NOMAD_TOKEN"]; t != "" {
		return t, tokenFromEnvFile, nil
	}
	if t := os.Getenv("NOMAD_TOKEN"); t != "" && sameAddr(os.Getenv("NOMAD_ADDR"), cl.Address) {
		return t, tokenFromShell, nil
	}
	return "", tokenNone, nil
}

func sameAddr(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// buildEnv returns the variables for cl in namespace ns, with token as given.
func buildEnv(cl ClusterCfg, ns, token string) Env {
	var e Env
	e.set("NOMAD_ADDR", cl.Address)
	e.set("NOMAD_TOKEN", token)
	e.set("NOMAD_NAMESPACE", ns)
	e.set("NOMAD_REGION", cl.Region)
	e.set("NOMAD_HTTP_AUTH", cl.HTTPAuth)
	e.set("NOMAD_CACERT", cl.CACert)
	e.set("NOMAD_CLIENT_CERT", cl.ClientCert)
	e.set("NOMAD_CLIENT_KEY", cl.ClientKey)
	return e
}

// processEnv returns os.Environ() with every NOMAD_* variable replaced by e,
// so a child process can never inherit another cluster's settings.
func (e Env) processEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NOMAD_") {
			out = append(out, kv)
		}
	}
	for _, k := range managedVars {
		if v, ok := e.vals[k]; ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

const (
	formatShell  = "shell"
	formatFish   = "fish"
	formatDotenv = "dotenv"
	formatJSON   = "json"
)

var envFormats = []string{formatShell, formatFish, formatDotenv, formatJSON}

// validShellFormat checks --format for commands that emit exports for eval.
func validShellFormat(f string) error {
	if f == formatShell || f == formatFish {
		return nil
	}
	return fmt.Errorf("unknown format %q; use shell or fish", f)
}

func validFormat(f string) error {
	for _, v := range envFormats {
		if f == v {
			return nil
		}
	}
	return fmt.Errorf("unknown format %q; use one of %s", f, strings.Join(envFormats, ", "))
}

// write prints e in the given format. Shell formats unset managed variables
// that e does not define.
func (e Env) write(w io.Writer, format string) error {
	switch format {
	case formatShell, formatFish:
		for _, k := range managedVars {
			v, ok := e.vals[k]
			switch {
			case ok && format == formatShell:
				fmt.Fprintf(w, "export %s=%s\n", k, shellQuote(v))
			case ok:
				fmt.Fprintf(w, "set -gx %s %s\n", k, fishQuote(v))
			case format == formatShell:
				fmt.Fprintf(w, "unset %s\n", k)
			default:
				fmt.Fprintf(w, "set -e %s\n", k)
			}
		}
	case formatDotenv:
		for _, k := range managedVars {
			if v, ok := e.vals[k]; ok {
				fmt.Fprintf(w, "%s=%s\n", k, v)
			}
		}
	case formatJSON:
		return writeJSON(w, e.vals)
	default:
		return validFormat(format)
	}
	return nil
}

// shellQuote single-quotes s for POSIX shells.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fishQuote single-quotes s for fish, where \\ and \' are escapes inside
// single quotes.
func fishQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeEnvFile writes e as dotenv to path with 0600 permissions.
func writeEnvFile(path string, e Env) error {
	var buf bytes.Buffer
	if err := e.write(&buf, formatDotenv); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o600)
}

// readEnvFile parses a dotenv file. A missing file yields an empty map.
func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		vals[strings.TrimSpace(k)] = v
	}
	return vals, sc.Err()
}
