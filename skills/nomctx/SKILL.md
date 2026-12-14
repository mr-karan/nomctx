---
name: nomctx
description: Run nomad CLI commands against a specific Nomad cluster and namespace with nomctx, without changing the user's active context or printing tokens. Use when a task needs `nomad` against a named cluster, when listing configured Nomad clusters or namespaces, when checking which cluster is active, or when the user asks to switch or log in to a Nomad cluster.
---

# nomctx

`nomctx` picks the `NOMAD_*` variables for a cluster defined in
`~/.config/nomctx/config.hcl`. Run `nomctx --help` or `nomctx <command> --help`
for the full reference.

## Run nomad against a cluster

Use `exec`. It replaces every `NOMAD_*` variable for that one command and
leaves the user's active context and shell untouched:

```sh
nomctx exec kite-prod -- nomad job status
nomctx exec kite-prod --namespace billing -- nomad job status -json api
```

- Always name the cluster. Don't rely on the active context or on
  `NOMAD_*` already in the environment.
- `--` is required. nomctx flags go before it; everything after it is the
  command, passed through untouched.
- Without `--namespace`, the cluster's configured namespace is used, else
  `default`.
- The exit code is the command's.

## Discover

```sh
nomctx clusters --json            # name, address, namespace, region, auth_method, active
nomctx namespaces kite-prod --json
nomctx current --json             # active cluster, namespace, token_source, shell_in_sync
```

None of these change state or print tokens.

## Rules

- Don't print tokens. Avoid `nomctx env` (it prints `NOMAD_TOKEN`), reading
  `~/.config/nomctx/*.env` or `config.hcl`, and `env | grep NOMAD`. If you
  need the address, use `clusters --json`.
- Don't run `use`, `ns`, `login` or bare `nomctx` unless the user asked to
  switch or log in. They change the active context for every shell.
- Never call them without an argument. Without a terminal they exit 2; with
  one they open fzf and wait.
- `login` opens a browser for SSO. Ask the user before running it, and use
  `nomctx login CLUSTER --persist` so the token goes to a 0600 file, not
  stdout. Then `exec` picks it up.

## When exec fails with 403 or "ACL token not found"

The token is missing or expired. Check `token_source` in
`nomctx current --json` (or for another cluster, ask the user). For SSO
clusters (`auth_method` set in `clusters --json`), ask the user to run
`nomctx login CLUSTER --persist`, or run it with their OK.

## Exit codes

`0` success, `1` error (unknown cluster, missing namespace, nomad failure),
`2` usage error (bad arguments or flags, missing argument without a
terminal). Errors and status lines go to stderr; stdout holds only exports,
lists or JSON.
