package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"golang.org/x/term"
)

// nomad runs the nomad CLI against env and returns its stdout. stderr is
// captured and included in the error.
func nomad(env Env, args ...string) ([]byte, error) {
	cmd := exec.Command("nomad", args...)
	cmd.Env = env.processEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("nomad %s against %s: %w: %s",
			strings.Join(args, " "), env.Get("NOMAD_ADDR"), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func listNamespaces(env Env) ([]string, error) {
	out, err := nomad(env, "namespace", "list", "-json")
	if err != nil {
		return nil, err
	}
	var nss []struct{ Name string }
	if err := json.Unmarshal(out, &nss); err != nil {
		return nil, fmt.Errorf("parsing namespace list: %w", err)
	}
	names := make([]string, 0, len(nss))
	for _, ns := range nss {
		names = append(names, ns.Name)
	}
	sort.Strings(names)
	return names, nil
}

type loginResult struct {
	SecretID      string `json:"SecretID"`
	ExpirationTTL string `json:"ExpirationTTL"`
}

// nomadLogin runs `nomad login` for cl. The browser prompt goes to the
// user's terminal through stderr; only the JSON result is captured.
func nomadLogin(cl ClusterCfg) (loginResult, error) {
	var res loginResult
	env := buildEnv(cl, "", "")
	cmd := exec.Command("nomad", "login", "-method="+cl.Auth.Method, "-json")
	cmd.Env = env.processEnv()
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return res, fmt.Errorf("nomad login to %s (%s): %w", cl.Name, cl.Address, err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return res, fmt.Errorf("parsing nomad login output: %w", err)
	}
	if res.SecretID == "" {
		return res, errors.New("nomad login returned no token")
	}
	return res, nil
}

// canPrompt reports whether an fzf picker can run: fzf is installed, stdin
// and stderr are terminals, and NOMCTX_NO_INTERACTIVE is unset. stdout is
// not checked because eval "$(nomctx)" captures it.
func canPrompt() bool {
	if os.Getenv("NOMCTX_NO_INTERACTIVE") != "" {
		return false
	}
	if _, err := exec.LookPath("fzf"); err != nil {
		return false
	}
	return isTerminal(os.Stdin) && isTerminal(os.Stderr)
}

func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// pick shows choices in fzf. The picker draws on /dev/tty, so stdout stays
// clean for eval.
func pick(prompt string, choices []string) (string, error) {
	if len(choices) == 0 {
		return "", fmt.Errorf("no %ss to choose from", prompt)
	}
	cmd := exec.Command("fzf", "--no-preview", "--prompt", prompt+"> ")
	cmd.Stdin = strings.NewReader(strings.Join(choices, "\n"))
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", errors.New("no selection made")
	}
	return strings.TrimSpace(out.String()), nil
}
