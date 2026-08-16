package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigFile(t *testing.T) {
	ws := t.TempDir()
	cfgPath := filepath.Join(ws, "pegasus.json")
	json := `{
		"model": "custom-model",
		"topn": 8,
		"temperature": 0.7,
		"max_iter": 40,
		"knowledge_bases": ["docs/.pegasus-kb", "/abs/kb"]
	}`
	if err := os.WriteFile(cfgPath, []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "custom-model" {
		t.Errorf("model = %q, want custom-model", cfg.Model)
	}
	if cfg.TopN != 8 {
		t.Errorf("topn = %d, want 8", cfg.TopN)
	}
	if cfg.Temperature != 0.7 {
		t.Errorf("temperature = %v, want 0.7", cfg.Temperature)
	}
	if cfg.MaxIter != 40 {
		t.Errorf("max_iter = %d, want 40", cfg.MaxIter)
	}
	if len(cfg.KnowledgeBases) != 2 {
		t.Fatalf("knowledge_bases = %v, want 2 entries", cfg.KnowledgeBases)
	}
	// Relative KB paths resolve against the workspace; absolute stay as-is.
	if cfg.KnowledgeBases[0] != filepath.Join(ws, "docs/.pegasus-kb") {
		t.Errorf("relative KB not resolved: %q", cfg.KnowledgeBases[0])
	}
	if cfg.KnowledgeBases[1] != "/abs/kb" {
		t.Errorf("absolute KB changed: %q", cfg.KnowledgeBases[1])
	}
}

func TestLoadDefaultsWhenNoFile(t *testing.T) {
	cfg, err := Load(t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TopN != DefaultTopN {
		t.Errorf("default topn = %d, want %d", cfg.TopN, DefaultTopN)
	}
	if cfg.Model != DefaultModel {
		t.Errorf("default model = %q, want %q", cfg.Model, DefaultModel)
	}
}
