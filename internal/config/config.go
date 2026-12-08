package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type Admin struct {
	Username string
	Name     string
	Email    string
	Password string
}

type Server struct {
	URL        string
	Admin      Admin
	SetupToken string
}

type Reconciler struct {
	Prune            bool
	Interval         time.Duration
	ReadyTimeout     time.Duration
	AllowVersionSkew bool
}

type Config struct {
	Server     Server
	Reconciler Reconciler
	Sections   jsonv.Object
	Secrets    []string
}

type Env func(key string) (string, bool)

const (
	defaultInterval     = 5 * time.Minute
	defaultReadyTimeout = 5 * time.Minute
)

func Load(path string, env Env) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	return Parse(data, env)
}

func Parse(data []byte, env Env) (*Config, error) {
	raw, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("parsing yaml: %w", err)
	}
	parsed, err := jsonv.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	root, ok := parsed.(jsonv.Object)
	if !ok {
		if jsonv.IsNull(parsed) {
			root = jsonv.Object{}
		} else {
			return nil, errors.New("config root must be a mapping")
		}
	}
	resolver := &secretResolver{env: env}
	resolved, err := jsonv.Transform(root, "", resolver.resolve)
	if err != nil {
		return nil, err
	}
	root = resolved.(jsonv.Object)

	cfg := &Config{Sections: jsonv.Object{}, Secrets: resolver.values()}
	for k, v := range root {
		switch k {
		case "server", "reconciler":
		default:
			cfg.Sections[k] = v
		}
	}
	if err := cfg.readServer(root["server"]); err != nil {
		return nil, err
	}
	if err := cfg.readReconciler(root["reconciler"]); err != nil {
		return nil, err
	}
	if err := cfg.applyEnv(env); err != nil {
		return nil, err
	}
	if cfg.Server.URL == "" {
		return nil, errors.New("server.url is required (or BOOKORBIT_URL)")
	}
	cfg.Server.URL = strings.TrimRight(cfg.Server.URL, "/")
	if cfg.Server.Admin.Username == "" || cfg.Server.Admin.Password == "" {
		return nil, errors.New("server.admin.username and server.admin.password are required")
	}
	for _, s := range []string{cfg.Server.Admin.Password, cfg.Server.SetupToken} {
		if s != "" {
			cfg.Secrets = append(cfg.Secrets, s)
		}
	}
	return cfg, nil
}

func (c *Config) readServer(v jsonv.Value) error {
	if v == nil {
		return nil
	}
	obj, ok := v.(jsonv.Object)
	if !ok {
		return errors.New("server must be a mapping")
	}
	for _, k := range jsonv.Keys(obj) {
		switch k {
		case "url":
			c.Server.URL = stringOf(obj[k])
		case "setupToken":
			c.Server.SetupToken = stringOf(obj[k])
		case "admin":
			admin, ok := obj[k].(jsonv.Object)
			if !ok {
				return errors.New("server.admin must be a mapping")
			}
			for _, ak := range jsonv.Keys(admin) {
				switch ak {
				case "username":
					c.Server.Admin.Username = stringOf(admin[ak])
				case "name":
					c.Server.Admin.Name = stringOf(admin[ak])
				case "email":
					c.Server.Admin.Email = stringOf(admin[ak])
				case "password":
					c.Server.Admin.Password = stringOf(admin[ak])
				default:
					return fmt.Errorf("unknown field server.admin.%s", ak)
				}
			}
		default:
			return fmt.Errorf("unknown field server.%s", k)
		}
	}
	return nil
}

func (c *Config) readReconciler(v jsonv.Value) error {
	c.Reconciler = Reconciler{Interval: defaultInterval, ReadyTimeout: defaultReadyTimeout}
	if v == nil {
		return nil
	}
	obj, ok := v.(jsonv.Object)
	if !ok {
		return errors.New("reconciler must be a mapping")
	}
	for _, k := range jsonv.Keys(obj) {
		switch k {
		case "prune":
			b, ok := obj[k].(jsonv.Bool)
			if !ok {
				return errors.New("reconciler.prune must be a boolean")
			}
			c.Reconciler.Prune = bool(b)
		case "allowVersionSkew":
			b, ok := obj[k].(jsonv.Bool)
			if !ok {
				return errors.New("reconciler.allowVersionSkew must be a boolean")
			}
			c.Reconciler.AllowVersionSkew = bool(b)
		case "interval":
			d, err := time.ParseDuration(stringOf(obj[k]))
			if err != nil {
				return fmt.Errorf("reconciler.interval: %w", err)
			}
			c.Reconciler.Interval = d
		case "readyTimeout":
			d, err := time.ParseDuration(stringOf(obj[k]))
			if err != nil {
				return fmt.Errorf("reconciler.readyTimeout: %w", err)
			}
			c.Reconciler.ReadyTimeout = d
		default:
			return fmt.Errorf("unknown field reconciler.%s", k)
		}
	}
	return nil
}

func (c *Config) applyEnv(env Env) error {
	setPlain := func(name string, target *string) {
		if v, ok := env(name); ok && v != "" {
			*target = v
		}
	}
	setSecret := func(name string, target *string) error {
		if v, ok := env(name); ok && v != "" {
			*target = v
		}
		if path, ok := env(name + "_FILE"); ok && path != "" {
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("%s_FILE: %w", name, err)
			}
			*target = strings.TrimRight(string(data), "\r\n")
		}
		return nil
	}
	setPlain("BOOKORBIT_URL", &c.Server.URL)
	setPlain("BOOKORBIT_ADMIN_USERNAME", &c.Server.Admin.Username)
	setPlain("BOOKORBIT_ADMIN_NAME", &c.Server.Admin.Name)
	setPlain("BOOKORBIT_ADMIN_EMAIL", &c.Server.Admin.Email)
	if err := setSecret("BOOKORBIT_ADMIN_PASSWORD", &c.Server.Admin.Password); err != nil {
		return err
	}
	if err := setSecret("BOOKORBIT_SETUP_TOKEN", &c.Server.SetupToken); err != nil {
		return err
	}
	if v, ok := env("BOOKORBIT_RECONCILER_PRUNE"); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("BOOKORBIT_RECONCILER_PRUNE: %w", err)
		}
		c.Reconciler.Prune = b
	}
	if v, ok := env("BOOKORBIT_RECONCILER_INTERVAL"); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("BOOKORBIT_RECONCILER_INTERVAL: %w", err)
		}
		c.Reconciler.Interval = d
	}
	return nil
}

func stringOf(v jsonv.Value) string {
	if s, ok := v.(jsonv.String); ok {
		return string(s)
	}
	return ""
}

type secretResolver struct {
	env  Env
	seen map[string]bool
}

func (r *secretResolver) resolve(path string, v jsonv.Value) (jsonv.Value, bool, error) {
	obj, ok := v.(jsonv.Object)
	if !ok || len(obj) != 1 {
		return v, false, nil
	}
	var value string
	if ref, ok := obj["env"].(jsonv.String); ok {
		got, present := r.env(string(ref))
		if !present || got == "" {
			return nil, false, fmt.Errorf("%s: environment variable %s is not set", path, ref)
		}
		value = got
	} else if ref, ok := obj["file"].(jsonv.String); ok {
		data, err := os.ReadFile(string(ref))
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		value = strings.TrimRight(string(data), "\r\n")
		if value == "" {
			return nil, false, fmt.Errorf("%s: secret file %s is empty", path, ref)
		}
	} else {
		return v, false, nil
	}
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	r.seen[value] = true
	return jsonv.String(value), true, nil
}

func (r *secretResolver) values() []string {
	out := make([]string, 0, len(r.seen))
	for s := range r.seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func Redact(text string, secrets []string) string {
	sorted := append([]string(nil), secrets...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, s := range sorted {
		if len(s) >= 4 {
			text = strings.ReplaceAll(text, s, "***")
		}
	}
	return text
}
