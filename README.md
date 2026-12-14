<a href="https://zerodha.tech"><img src="https://zerodha.tech/static/images/github-badge.svg" align="right" /></a>

# nomctx

Faster way to switch between [Nomad](https://www.nomadproject.io/) clusters and namespaces. Inspired from [kubectx](https://github.com/ahmetb/kubectx/).

![nomctx demo GIF](assets/demo.gif)

## Why was this created

If you're operating multiple Nomad clusters, switching between these clusters is a cumbersome task of exporting variables in shell. Ideally `nomad`, should use a file similar to `~/.kube/config` for authenticating against multiple clusters as described in this [issue](https://github.com/hashicorp/nomad/issues/11043). Since this feature isn't available as of yet, I've created `nomctx` which can emit the [environment-variables](https://www.nomadproject.io/docs/commands#environment-variables) required by `nomad` CLI for authentication.

## Installation

- Binaries: [Releases](https://github.com/mr-karan/nomctx/releases).
- Go: `go install github.com/mr-karan/nomctx@latest`
- Nix: `nix profile install github:mr-karan/nomctx`

To run:

```bash
$ nomctx
```

By default `nomctx` reads `~/.config/nomctx/config.hcl`. Override it with `--config=/path/to/config.hcl` or `NOMCTX_CONFIG`.

## Usage

```
nomctx use CLUSTER [--namespace NS] [--persist]   make CLUSTER active, print its exports
nomctx ns NAMESPACE                               switch namespace on the active cluster
nomctx login [CLUSTER] [--persist]                SSO login, then 'use' with the new token
nomctx clusters [--json]                          list clusters
nomctx namespaces [CLUSTER] [--json]              list namespaces on a cluster
nomctx current [--json]                           show the active context
nomctx env [CLUSTER] [--format shell|fish|dotenv|json]   print variables, change nothing
nomctx exec CLUSTER [--namespace NS] -- COMMAND   run one command against CLUSTER
nomctx add-cluster NAME --addr URL [...]          add a cluster to the config
```

`set-cluster`, `switch-cluster`, `set-namespace`, `switch-namespace`, `list-clusters`, `list-namespaces` and `current-context` still work as aliases. Flags can go before or after arguments. Run `nomctx --help` or `nomctx <command> --help` for details.

Switching commands print exports on stdout and status messages on stderr, so wrap them in `eval`:

```bash
eval "$(nomctx use prod)"         # bash, zsh
nomctx use prod --format fish | source
```

The output also unsets any `NOMAD_*` variable the new cluster does not define, so a token or TLS setting from the previous cluster can't leak over:

```bash
$ nomctx use local
nomctx: active context: local (http://127.0.0.1:4646), namespace default
export NOMAD_ADDR='http://127.0.0.1:4646'
export NOMAD_NAMESPACE='default'
unset NOMAD_TOKEN
unset NOMAD_REGION
...
```

### Interactive mode

With [`fzf`](https://github.com/junegunn/fzf) installed, `nomctx`, `nomctx use` and `nomctx ns` without an argument open a picker. It only opens when stdin and stderr are terminals; scripts and agents get exit code 2 and a list of valid choices instead. Set `NOMCTX_NO_INTERACTIVE=1` to turn it off.

```bash
eval "$(nomctx)"
```

![nomctx cluster img](assets/nomctx_clusters.png)

![nomctx namespace img](assets/nomctx_namespaces.png)

### Login with SSO

For a cluster with an `auth` block, `login` runs `nomad login` (which opens a browser) and switches to the cluster with the new token:

```bash
nomctx login prod --persist       # save the token to ~/.config/nomctx/prod.env
eval "$(nomctx login prod)"       # or export it in this shell
```

Without a cluster, it logs in to the active one.

### Run a command against a cluster

`exec` runs one command with that cluster's variables. The `--` is required, and everything after it goes to the command untouched. It ignores the `NOMAD_*` variables in your shell and doesn't change the active context:

```bash
nomctx exec prod -- nomad job status
nomctx exec prod -n billing -- nomad alloc status 1234
```

### Tokens

The token for a cluster is the first of:

1. `token` in `config.hcl`
2. `NOMAD_TOKEN` in `~/.config/nomctx/<cluster>.env`, written by `--persist`
3. `NOMAD_TOKEN` in the environment, when `NOMAD_ADDR` matches the cluster's address

So after `nomctx login prod --persist`, `use`, `env`, `exec` and `namespaces` pick up the token without another login.

### Persist variables

With `--persist`, `use` and `login` write the variables to `~/.config/nomctx/<cluster>.env` (mode 0600) and print nothing on stdout:

```bash
$ nomctx use dev --persist
$ cat ~/.config/nomctx/dev.env
NOMAD_ADDR=http://127.0.0.1:4646
NOMAD_NAMESPACE=default
```

### Add a cluster

```bash
nomctx add-cluster dev --addr http://127.0.0.1:4646
nomctx add-cluster prod --addr https://nomad.example.com --namespace web --region blr --auth-method oidc
```

Other flags: `--token`, `--http-auth`, `--cacert`, `--client-cert`, `--client-key`. The cluster is appended to the `--config` file, which is created if missing.

### Scripts and AI agents

- Prefer `exec CLUSTER -- ...` and the `--json` flags on `clusters`, `namespaces` and `current`.
- Exit codes: `0` success, `1` error, `2` usage error. `exec` returns the command's exit code.
- [`skills/nomctx/SKILL.md`](skills/nomctx/SKILL.md) is an agent skill describing safe use.

## Configuration

A sample config with three clusters:

```hcl
cluster "dev" {
  address   = "http://127.0.0.1:4646"
  namespace = "default"
}

cluster "uat" {
  address = "https://nomad.hashicorp.rocks"
  auth {
    method   = "gitlab"
    provider = "nomad"
  }
}

cluster "prod" {
  address   = "http://10.0.0.3:4646"
  namespace = "blue"
  region    = "blr"
  token     = "f8cb5774-749a-4548-acc9-054df3b52e83"
}
```

## LICENSE

See [LICENSE](./LICENSE)
