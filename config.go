package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsimple"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

const defaultNamespace = "default"

type ClusterCfg struct {
	Name       string   `hcl:",label"`
	Address    string   `hcl:"address"`
	Namespace  string   `hcl:"namespace,optional"`
	Region     string   `hcl:"region,optional"`
	HTTPAuth   string   `hcl:"http_auth,optional"`
	Token      string   `hcl:"token,optional"`
	CACert     string   `hcl:"cacert,optional"`
	ClientCert string   `hcl:"clientcert,optional"`
	ClientKey  string   `hcl:"clientkey,optional"`
	Auth       *AuthCfg `hcl:"auth,block"`
}

type AuthCfg struct {
	Method   string `hcl:"method"`
	Provider string `hcl:"provider"`
}

type Config struct {
	Clusters []ClusterCfg `hcl:"cluster,block"`
}

// ContextCfg is the active cluster and namespace, stored in context.hcl.
type ContextCfg struct {
	Cluster   string `hcl:"cluster"`
	Namespace string `hcl:"namespace"`
}

// stateDir holds context.hcl and the <cluster>.env files. It is
// ~/.config/nomctx regardless of --config.
func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "nomctx"), nil
}

func defaultConfigPath() string {
	dir, err := stateDir()
	if err != nil {
		return "config.hcl"
	}
	return filepath.Join(dir, "config.hcl")
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return cfg, fmt.Errorf("config file %s not found; create it with 'nomctx add-cluster' or pass --config", path)
	}
	if err := hclsimple.DecodeFile(path, nil, &cfg); err != nil {
		return cfg, fmt.Errorf("loading config %s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, cl := range cfg.Clusters {
		if seen[cl.Name] {
			return cfg, fmt.Errorf("config %s: cluster %q is defined more than once", path, cl.Name)
		}
		seen[cl.Name] = true
	}
	return cfg, nil
}

func (c Config) clusterNames() []string {
	names := make([]string, 0, len(c.Clusters))
	for _, cl := range c.Clusters {
		names = append(names, cl.Name)
	}
	return names
}

func (c Config) lookup(name string) (ClusterCfg, error) {
	for _, cl := range c.Clusters {
		if cl.Name == name {
			return cl, nil
		}
	}
	names := c.clusterNames()
	sort.Strings(names)
	return ClusterCfg{}, fmt.Errorf("unknown cluster %q; configured clusters: %v", name, names)
}

func contextPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "context.hcl"), nil
}

// loadContext returns the saved context. ok is false when none has been saved.
func loadContext() (ctx ContextCfg, ok bool, err error) {
	path, err := contextPath()
	if err != nil {
		return ctx, false, err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return ctx, false, nil
	}
	if err := hclsimple.DecodeFile(path, nil, &ctx); err != nil {
		return ctx, false, fmt.Errorf("loading context %s: %w", path, err)
	}
	return ctx, true, nil
}

func saveContext(ctx ContextCfg) error {
	path, err := contextPath()
	if err != nil {
		return err
	}
	f := hclwrite.NewEmptyFile()
	f.Body().SetAttributeValue("cluster", cty.StringVal(ctx.Cluster))
	f.Body().SetAttributeValue("namespace", cty.StringVal(ctx.Namespace))
	return writeFileAtomic(path, f.Bytes(), 0o644)
}

// writeFileAtomic writes data to a temp file beside path and renames it into
// place, so readers never see a partial file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// envFilePath is where `--persist` writes a cluster's variables.
func envFilePath(cluster string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sanitizeFilename(cluster)+".env"), nil
}

var unsafeFilenameChars = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func sanitizeFilename(name string) string {
	return unsafeFilenameChars.ReplaceAllString(name, "-")
}

// appendCluster adds a cluster block to the config file at path.
func appendCluster(path string, cl ClusterCfg) error {
	src, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading config %s: %w", path, err)
	}

	f, diags := hclparse.NewParser().ParseHCL(src, path)
	if diags.HasErrors() {
		return fmt.Errorf("parsing config %s: %s", path, diags.Error())
	}
	content, _, diags := f.Body.PartialContent(&hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "cluster", LabelNames: []string{"name"}}},
	})
	if diags.HasErrors() {
		return fmt.Errorf("parsing config %s: %s", path, diags.Error())
	}
	for _, b := range content.Blocks {
		if b.Labels[0] == cl.Name {
			return fmt.Errorf("cluster %q already exists in %s", cl.Name, path)
		}
	}

	wf, diags := hclwrite.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		return fmt.Errorf("parsing config %s: %s", path, diags.Error())
	}
	root := wf.Body()
	if len(src) > 0 {
		root.AppendNewline()
	}
	body := root.AppendNewBlock("cluster", []string{cl.Name}).Body()
	set := func(k, v string) {
		if v != "" {
			body.SetAttributeValue(k, cty.StringVal(v))
		}
	}
	set("address", cl.Address)
	set("namespace", cl.Namespace)
	set("region", cl.Region)
	set("token", cl.Token)
	set("http_auth", cl.HTTPAuth)
	set("cacert", cl.CACert)
	set("clientcert", cl.ClientCert)
	set("clientkey", cl.ClientKey)
	if cl.Auth != nil {
		auth := body.AppendNewBlock("auth", nil).Body()
		auth.SetAttributeValue("method", cty.StringVal(cl.Auth.Method))
		auth.SetAttributeValue("provider", cty.StringVal(cl.Auth.Provider))
	}

	return writeFileAtomic(path, hclwrite.Format(wf.Bytes()), 0o600)
}
