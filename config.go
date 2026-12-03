package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

// Subset of the process-compose schema that maps onto Herdr tabs.
type Proc struct {
	Command      string   `yaml:"command"`
	WorkingDir   string   `yaml:"working_dir"`
	Description  string   `yaml:"description"`
	Namespace    string   `yaml:"namespace"`
	Disabled     bool     `yaml:"disabled"`
	Environment  []string `yaml:"environment"`
	Availability struct {
		Restart string `yaml:"restart"` // always | on_failure | no (default)
	} `yaml:"availability"`

	Name        string `yaml:"-"`
	rawCommand  string
	alternative bool
	launchShell string
}

type Scheduling struct {
	MaxParallel int `yaml:"max_parallel"`
	Memory      struct {
		Enabled             bool `yaml:"enabled"`
		MinAvailableMB      int  `yaml:"min_available_mb"`
		MinAvailablePercent int  `yaml:"min_available_percent"`
	} `yaml:"memory"`
}

type Config struct {
	Scheduling Scheduling        `yaml:"scheduling"`
	Name       string            `yaml:"name"`
	Vars       map[string]string `yaml:"vars"`
	Processes  map[string]*Proc  `yaml:"processes"`

	Order   []string `yaml:"-"` // process names in file order
	Dir     string   `yaml:"-"` // directory of the config file
	Path    string   `yaml:"-"` // absolute path of the config file
	Derived bool     `yaml:"-"` // Name came from the content hash, not the user
	WorkDir string   `yaml:"-"` // explicit working-directory override, if any
}

var configNames = []string{
	"process-compose-x.yaml", "process-compose-x.yml",
	"process-compose.yaml", "process-compose.yml",
}

// FindConfig walks up from the working directory looking for a config file.
func FindConfig(path string) (string, error) {
	if path != "" {
		return filepath.Abs(path)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		for _, n := range configNames {
			p := filepath.Join(dir, n)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s found (searched up from the working directory)", configNames[0])
		}
		dir = parent
	}
}

func Load(path string) (*Config, error) {
	return LoadWithWorkDir(path, "")
}

// LoadWithWorkDir overrides every process working directory when workDir is set.
func LoadWithWorkDir(path, workDir string) (*Config, error) {
	return loadWithEnvironment(path, workDir, nil)
}

// A nil environment means the current process environment.
func loadWithEnvironment(path, workDir string, environment []string) (*Config, error) {
	if workDir != "" {
		var err error
		workDir, err = filepath.Abs(workDir)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(workDir)
		if err != nil {
			return nil, fmt.Errorf("workdir: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("workdir %q is not a directory", workDir)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	if len(cfg.Processes) == 0 {
		return nil, fmt.Errorf("%s: no processes", path)
	}

	if cfg.Scheduling.MaxParallel < 0 || cfg.Scheduling.Memory.MinAvailableMB < 0 || cfg.Scheduling.Memory.MinAvailablePercent < 0 || cfg.Scheduling.Memory.MinAvailablePercent > 100 {
		return nil, fmt.Errorf("scheduling: max_parallel and memory thresholds must be non-negative; min_available_percent must be at most 100")
	}
	if cfg.Scheduling.Memory.Enabled && cfg.Scheduling.Memory.MinAvailableMB == 0 && cfg.Scheduling.Memory.MinAvailablePercent == 0 {
		cfg.Scheduling.Memory.MinAvailablePercent = 20
	}

	// Second pass purely to keep the file's process order in the TUI.
	var doc struct {
		Processes yaml.Node `yaml:"processes"`
	}
	if err := yaml.Unmarshal(raw, &doc); err == nil {
		for i := 0; i+1 < len(doc.Processes.Content); i += 2 {
			cfg.Order = append(cfg.Order, doc.Processes.Content[i].Value)
		}
	}

	cfg.Dir, cfg.Path, cfg.WorkDir = filepath.Dir(path), path, workDir
	if cfg.Name == "" {
		// identity follows the file's contents, so the same config opened from
		// anywhere lands on the session that is already running it
		identity := raw
		if workDir != "" {
			identity = append(append([]byte(nil), raw...), []byte("\x00"+workDir)...)
		}
		cfg.Name, cfg.Derived = "pcx-"+hash(identity), true
	}
	if workDir != "" && !cfg.Derived {
		cfg.Name += "-" + hash([]byte(workDir))
	}
	cfg.Name = sanitize(cfg.Name)

	for name, p := range cfg.Processes {
		if p.Command == "" {
			return nil, fmt.Errorf("process %q: no command", name)
		}
		p.Name = name
		p.rawCommand = p.Command
		p.Command = expandWithEnvironment(p.Command, cfg.Vars, environment)
		p.WorkingDir = expandWithEnvironment(p.WorkingDir, cfg.Vars, environment)
		if workDir != "" {
			p.WorkingDir = workDir
		}
		if p.WorkingDir == "" {
			p.WorkingDir = "."
		}
		if !filepath.IsAbs(p.WorkingDir) {
			p.WorkingDir = filepath.Join(cfg.Dir, p.WorkingDir)
		}
		for i, e := range p.Environment {
			p.Environment[i] = expandWithEnvironment(e, cfg.Vars, environment)
		}
		if p.Namespace == "" {
			p.Namespace = "default"
		}
	}
	return &cfg, nil
}

// expand resolves ${ENV} first, then the Go template against vars — the same
// two-step process-compose uses for '{{or "${WORKING_DIR}" .WORKING_DIR}}'.
func expand(s string, vars map[string]string) string {
	return expandWithEnvironment(s, vars, nil)
}

func expandWithEnvironment(s string, vars map[string]string, environment []string) string {
	if s == "" {
		return s
	}
	if environment == nil {
		s = os.ExpandEnv(s)
	} else {
		values := map[string]string{}
		for _, entry := range environment {
			if k, v, ok := strings.Cut(entry, "="); ok {
				values[k] = v
			}
		}
		s = os.Expand(s, func(key string) string { return values[key] })
	}
	return expandTemplate(s, vars)
}

func expandTemplate(s string, vars map[string]string) string {
	t, err := template.New("v").Parse(s)
	if err != nil {
		return s
	}
	var b bytes.Buffer
	if t.Execute(&b, vars) != nil {
		return s
	}
	return b.String()
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:4])
}

func sanitize(s string) string {
	return strings.NewReplacer(":", "-", ".", "-", " ", "-").Replace(s)
}

// Namespaces returns namespaces and their processes, in file order.
func (c *Config) Namespaces() ([]string, map[string][]*Proc) {
	var order []string
	byNS := map[string][]*Proc{}
	for _, name := range c.names() {
		p := c.Processes[name]
		if _, ok := byNS[p.Namespace]; !ok {
			order = append(order, p.Namespace)
		}
		byNS[p.Namespace] = append(byNS[p.Namespace], p)
	}
	return order, byNS
}

func (c *Config) names() []string {
	if len(c.Order) == len(c.Processes) {
		return c.Order
	}
	out := make([]string, 0, len(c.Processes))
	for n := range c.Processes {
		out = append(out, n)
	}
	return out
}
