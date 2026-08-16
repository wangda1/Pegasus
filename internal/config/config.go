// Package config loads runtime configuration for the Pegasus agent.
//
// Configuration precedence for the DeepSeek API key:
//  1. DEEPSEEK_API_KEY environment variable.
//  2. The `api-key: <key>` line inside the deeepseek.auth file at the repo root.
package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Config holds all knobs required to run the agent.
type Config struct {
	APIKey    string // DeepSeek API key.
	BaseURL   string // OpenAI-compatible base URL.
	Model     string // Model name, e.g. deepseek-v4-pro.
	Workspace string // Absolute path the agent is confined to.
	TraceDir  string // Directory where trajectory JSONL files are written.
	MaxIter   int    // Hard ceiling on ReAct iterations per task.
	AutoYes   bool   // Auto-approve every high-risk action (non-interactive).
	Verbose   bool   // Emit debug-level logs.

	// Knowledge / RAG settings (typically set via the config file).
	KnowledgeBases []string // extra knowledge-base directories to query (built by make_knowledge).
	TopN           int      // number of memory/KB clues to retrieve for Plan-Act tasks.
	Temperature    float64  // when >0, overrides the per-mode sampling temperature.
}

// Defaults used when a value is not provided via flags or environment.
const (
	DefaultBaseURL = "https://api.deepseek.com"
	DefaultModel   = "deepseek-v4-pro"
	DefaultMaxIter = 25
	DefaultTopN    = 5
)

// fileConfig mirrors the on-disk JSON config file. All fields are optional.
type fileConfig struct {
	Model          string   `json:"model"`
	BaseURL        string   `json:"base_url"`
	MaxIter        int      `json:"max_iter"`
	Temperature    float64  `json:"temperature"`
	TopN           int      `json:"topn"`
	KnowledgeBases []string `json:"knowledge_bases"`
	TraceDir       string   `json:"trace_dir"`
}

// Load resolves configuration, applying defaults, reading the API key, and
// merging an optional JSON config file. Precedence: caller flags/env (applied
// after Load) > config file > built-in defaults.
//
// configPath may be empty; if so, Load looks for `<workspace>/pegasus.json` then
// `<workspace>/.pegasus/config.json`.
func Load(workspace, authFile, configPath string) (*Config, error) {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace: %w", err)
	}
	cfg := &Config{
		BaseURL:   envOr("DEEPSEEK_BASE_URL", DefaultBaseURL),
		Model:     envOr("DEEPSEEK_MODEL", DefaultModel),
		Workspace: abs,
		TraceDir:  filepath.Join(abs, ".pegasus", "trajectory"),
		MaxIter:   DefaultMaxIter,
		TopN:      DefaultTopN,
	}

	if err := cfg.applyFile(resolveConfigPath(abs, configPath)); err != nil {
		return nil, err
	}

	cfg.APIKey = os.Getenv("DEEPSEEK_API_KEY")
	if cfg.APIKey == "" && authFile != "" {
		if key := readAuthKey(authFile); key != "" {
			cfg.APIKey = key
		}
	}
	return cfg, nil
}

// resolveConfigPath returns the config file to use, or "" if none exists.
func resolveConfigPath(workspace, explicit string) string {
	if explicit != "" {
		return explicit
	}
	for _, cand := range []string{
		filepath.Join(workspace, "pegasus.json"),
		filepath.Join(workspace, ".pegasus", "config.json"),
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

// applyFile merges a JSON config file into cfg (no-op if path is empty).
func (cfg *Config) applyFile(path string) error {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	var fc fileConfig
	if err := json.Unmarshal(b, &fc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if fc.Model != "" {
		cfg.Model = fc.Model
	}
	if fc.BaseURL != "" {
		cfg.BaseURL = fc.BaseURL
	}
	if fc.MaxIter > 0 {
		cfg.MaxIter = fc.MaxIter
	}
	if fc.Temperature > 0 {
		cfg.Temperature = fc.Temperature
	}
	if fc.TopN > 0 {
		cfg.TopN = fc.TopN
	}
	if fc.TraceDir != "" {
		cfg.TraceDir = fc.TraceDir
	}
	// Knowledge-base paths are resolved relative to the workspace when relative.
	for _, kb := range fc.KnowledgeBases {
		if kb == "" {
			continue
		}
		if !filepath.IsAbs(kb) {
			kb = filepath.Join(cfg.Workspace, kb)
		}
		cfg.KnowledgeBases = append(cfg.KnowledgeBases, kb)
	}
	return nil
}

// readAuthKey extracts the value after `api-key:` from the auth file.
func readAuthKey(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if idx := strings.Index(strings.ToLower(line), "api-key:"); idx >= 0 {
			return strings.TrimSpace(line[idx+len("api-key:"):])
		}
	}
	return ""
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
