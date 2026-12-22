// Package config loads collector settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every setting the collector needs.
type Config struct {
	GeminiAPIKey     string
	GeminiModel      string
	LLMProvider      string
	ProjectID        string
	DatabaseID       string
	Location         *time.Location
	PromptsDir       string
	MaxItems         int
	LookbackEditions int
	ThinkingLevel    string
	MaxOutputTokens  int
	LLMTimeout       time.Duration
	MaxAttempts      int
	DryRun           bool
}

// Load reads the configuration from the environment.
func Load() (*Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (*Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	var errs []error
	intVar := func(key string, def, min, max int) int {
		raw := get(key, strconv.Itoa(def))
		n, err := strconv.Atoi(raw)
		if err != nil || n < min || n > max {
			errs = append(errs, fmt.Errorf("%s must be an integer between %d and %d, got %q", key, min, max, raw))
			return def
		}
		return n
	}

	cfg := &Config{
		GeminiAPIKey:     get("GEMINI_API_KEY", ""),
		GeminiModel:      get("GEMINI_MODEL", "gemini-helium"),
		LLMProvider:      strings.ToLower(get("LLM_PROVIDER", "gemini")),
		ProjectID:        get("GCP_PROJECT_ID", get("GOOGLE_CLOUD_PROJECT", "")),
		DatabaseID:       get("FIRESTORE_DATABASE_ID", "ireland-news"),
		PromptsDir:       get("PROMPTS_DIR", "prompts"),
		MaxItems:         intVar("MAX_ITEMS", 8, 1, 8),
		LookbackEditions: intVar("LOOKBACK_EDITIONS", 10, 0, 20),
		ThinkingLevel:    strings.ToLower(get("THINKING_LEVEL", "low")),
		MaxOutputTokens:  intVar("MAX_OUTPUT_TOKENS", 32768, 1024, 65536),
		MaxAttempts:      intVar("MAX_ATTEMPTS", 3, 1, 5),
	}
	// THINKING_LEVEL="none" omits the thinking config entirely.
	if cfg.ThinkingLevel == "none" {
		cfg.ThinkingLevel = ""
	}

	if cfg.GeminiAPIKey == "" {
		errs = append(errs, errors.New("GEMINI_API_KEY is required"))
	}
	if cfg.LLMProvider != "gemini" {
		errs = append(errs, fmt.Errorf("LLM_PROVIDER %q is not supported yet (only \"gemini\")", cfg.LLMProvider))
	}

	tz := get("TIMEZONE", "Europe/Dublin")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		errs = append(errs, fmt.Errorf("TIMEZONE %q: %w", tz, err))
		loc = time.UTC
	}
	cfg.Location = loc

	timeout := get("LLM_TIMEOUT", "120s")
	d, err := time.ParseDuration(timeout)
	if err != nil || d <= 0 {
		errs = append(errs, fmt.Errorf("LLM_TIMEOUT must be a positive duration, got %q", timeout))
		d = 120 * time.Second
	}
	cfg.LLMTimeout = d

	dry := get("DRY_RUN", "false")
	cfg.DryRun, err = strconv.ParseBool(dry)
	if err != nil {
		errs = append(errs, fmt.Errorf("DRY_RUN must be true or false, got %q", dry))
	}

	if cfg.ProjectID == "" && !cfg.DryRun {
		errs = append(errs, errors.New("GCP_PROJECT_ID is required unless DRY_RUN=true"))
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return cfg, nil
}
