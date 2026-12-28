// Command collector runs one collection as a Cloud Run job.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // the distroless image has no zoneinfo

	"github.com/ayashiro/ireland-news-collector/internal/collect"
	"github.com/ayashiro/ireland-news-collector/internal/config"
	"github.com/ayashiro/ireland-news-collector/internal/gemini"
	"github.com/ayashiro/ireland-news-collector/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			// Cloud Logging reads "severity" and "message".
			switch a.Key {
			case slog.LevelKey:
				a.Key = "severity"
			case slog.MessageKey:
				a.Key = "message"
			}
			return a
		},
	}))
	if err := run(logger); err != nil {
		logger.Error("collection failed", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var st store.Store
	if cfg.ProjectID != "" {
		st = store.NewFirestore(cfg.ProjectID, cfg.DatabaseID)
	} else {
		// DRY_RUN without a project: no history, nothing written.
		st = emptyStore{}
	}

	gen := gemini.NewClient(cfg.GeminiAPIKey, cfg.GeminiModel, cfg.ThinkingLevel, cfg.MaxOutputTokens, cfg.LLMTimeout)
	c, err := collect.New(gen, st, collect.Options{
		Provider:         cfg.LLMProvider,
		Model:            cfg.GeminiModel,
		PromptPath:       filepath.Join(cfg.PromptsDir, "collector_ja.txt"),
		Location:         cfg.Location,
		MaxItems:         cfg.MaxItems,
		LookbackEditions: cfg.LookbackEditions,
		MaxAttempts:      cfg.MaxAttempts,
		DryRun:           cfg.DryRun,
		Logger:           logger,
	})
	if err != nil {
		return err
	}

	out, err := c.Run(ctx, time.Now())
	if err != nil {
		return err
	}
	if cfg.DryRun && out.Edition != nil {
		b, _ := json.MarshalIndent(out.Edition, "", "  ")
		logger.Info("dry run: edition not written", "edition", json.RawMessage(b))
	}
	return nil
}

type emptyStore struct{}

func (emptyStore) EditionExists(context.Context, string) (bool, error)          { return false, nil }
func (emptyStore) RecentEditions(context.Context, int) ([]store.Edition, error) { return nil, nil }
func (emptyStore) ActiveEditions(context.Context, time.Time) ([]store.Edition, error) {
	return nil, nil
}
func (emptyStore) CreateEdition(context.Context, store.Edition) error { return nil }
