package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(env(map[string]string{"GEMINI_API_KEY": "k", "GCP_PROJECT_ID": "p"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GeminiModel != "gemini-helium" || cfg.DatabaseID != "ireland-news" || cfg.Location.String() != "Europe/Dublin" ||
		cfg.MaxItems != 8 || cfg.LookbackEditions != 10 || cfg.ThinkingLevel != "low" ||
		cfg.MaxOutputTokens != 32768 || cfg.LLMTimeout != 120*time.Second || cfg.MaxAttempts != 3 || cfg.DryRun {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadErrors(t *testing.T) {
	_, err := load(env(map[string]string{"LLM_PROVIDER": "claude", "MAX_ITEMS": "20", "TIMEZONE": "Nowhere/X"}))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"GEMINI_API_KEY", "LLM_PROVIDER", "MAX_ITEMS", "TIMEZONE", "GCP_PROJECT_ID"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in %v", want, err)
		}
	}
}

func TestLoadDryRunWithoutProject(t *testing.T) {
	cfg, err := load(env(map[string]string{"GEMINI_API_KEY": "k", "DRY_RUN": "true", "THINKING_LEVEL": "none"}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DryRun || cfg.ThinkingLevel != "" {
		t.Fatalf("%+v", cfg)
	}
}
