// Package collect runs one collection: it asks Gemini (with Google Search) for
// Irish daily-life news, verifies and de-duplicates the result, and stores it as
// an edition.
package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/edition"
	"github.com/ayashiro/ireland-news-collector/internal/gemini"
	"github.com/ayashiro/ireland-news-collector/internal/store"
	"github.com/ayashiro/ireland-news-collector/internal/textlimit"
	"github.com/ayashiro/ireland-news-collector/internal/urlnorm"
	"github.com/ayashiro/ireland-news-collector/internal/validity"
)

// Generator is the part of the Gemini client the collector uses.
type Generator interface {
	Generate(ctx context.Context, prompt string) (*gemini.Result, error)
	ResolveRedirect(ctx context.Context, raw string) string
}

// Options configures a Collector.
type Options struct {
	Provider         string
	Model            string
	PromptPath       string
	Location         *time.Location
	MaxItems         int
	LookbackEditions int
	MaxAttempts      int
	DryRun           bool
	Logger           *slog.Logger
}

// Collector runs collections.
type Collector struct {
	gen   Generator
	store store.Store
	opts  Options
	tmpl  *template.Template
}

// Outcome describes what a Run did.
type Outcome struct {
	Edition *store.Edition // nil when skipped
	Skipped bool           // the edition already existed
	Written bool           // false in dry-run mode
}

// New creates a Collector and parses the prompt template.
func New(gen Generator, st store.Store, opts Options) (*Collector, error) {
	if opts.Location == nil {
		opts.Location = time.UTC
	}
	if opts.MaxItems <= 0 {
		opts.MaxItems = 8
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 3
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	raw, err := os.ReadFile(opts.PromptPath)
	if err != nil {
		return nil, fmt.Errorf("read prompt %s: %w", opts.PromptPath, err)
	}
	tmpl, err := template.New(filepath.Base(opts.PromptPath)).Option("missingkey=error").Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse prompt %s: %w", opts.PromptPath, err)
	}
	return &Collector{gen: gen, store: st, opts: opts, tmpl: tmpl}, nil
}

// searchLookbackDays is how many days back the prompt asks Gemini to search.
const searchLookbackDays = 3

// maxFollowUps bounds how many later periods an item may carry, matching the prompt.
const maxFollowUps = 3

type promptData struct {
	Date        string
	WindowStart string
	WindowEnd   string
	SearchStart string
	SearchEnd   string
	MaxItems    int
	Previous    []previousItem
	Active      []*activeItem
}

type previousItem struct {
	Headline string
	URL      string
}

// Run collects the edition for now. If the edition already exists it returns
// without calling the model.
func (c *Collector) Run(ctx context.Context, now time.Time) (*Outcome, error) {
	log := c.opts.Logger
	id := edition.ID(now, c.opts.Location)

	if !c.opts.DryRun {
		exists, err := c.store.EditionExists(ctx, id)
		if err != nil {
			return nil, err
		}
		if exists {
			log.Info("edition already exists; nothing to do", "editionId", id)
			return &Outcome{Skipped: true}, nil
		}
	}

	recent, err := c.store.RecentEditions(ctx, c.opts.LookbackEditions)
	if err != nil {
		return nil, err
	}
	var prevEnd time.Time
	if len(recent) > 0 {
		prevEnd = recent[0].WindowEnd
	}
	start, end := edition.Window(now, prevEnd)

	seenURLs := map[string]bool{}
	var previous []previousItem
	for _, e := range recent {
		for _, it := range e.Items {
			if it.URL != "" {
				seenURLs[it.URL] = true
			}
			previous = append(previous, previousItem{Headline: it.Headline, URL: it.URL})
		}
	}

	activeEditions, err := c.store.ActiveEditions(ctx, now)
	if err != nil {
		return nil, err
	}
	active := activeItems(activeEditions, now, c.opts.Location)
	for _, a := range active {
		if a.URL != "" {
			seenURLs[a.URL] = true
		}
	}

	endLocal := end.In(c.opts.Location)
	searchStart := endLocal.AddDate(0, 0, -searchLookbackDays)

	prompt, err := c.renderPrompt(promptData{
		Date:        now.In(c.opts.Location).Format("2006-01-02"),
		WindowStart: start.In(c.opts.Location).Format("2006-01-02 15:04"),
		WindowEnd:   endLocal.Format("2006-01-02 15:04"),
		SearchStart: searchStart.Format("2006-01-02 15:04"),
		SearchEnd:   endLocal.Format("2006-01-02 15:04"),
		MaxItems:    c.opts.MaxItems,
		Previous:    previous,
		Active:      active,
	})
	if err != nil {
		return nil, err
	}

	var (
		usage    gemini.Usage
		attempts int64
		parsed   *rawResponse
		res      *gemini.Result
		lastErr  error
	)
	for attempts < int64(c.opts.MaxAttempts) {
		attempts++
		r, genErr := c.gen.Generate(ctx, prompt)
		if r != nil {
			usage = usage.Add(r.Usage)
		}
		if genErr != nil && r == nil {
			// Transport or API error: fail and let Cloud Run retry the job.
			return nil, fmt.Errorf("attempt %d: %w", attempts, genErr)
		}
		if genErr != nil {
			lastErr = genErr
			log.Warn("model returned no usable text; retrying", "attempt", attempts, "error", genErr)
			continue
		}
		p, parseErr := parseResponse(r.Text)
		if parseErr != nil {
			lastErr = parseErr
			log.Warn("model output was not valid; retrying", "attempt", attempts, "error", parseErr)
			continue
		}
		parsed, res, lastErr = p, r, nil
		break
	}
	if res == nil {
		return nil, fmt.Errorf("no valid model output after %d attempts: %w", attempts, lastErr)
	}

	items, replaces := c.buildItems(ctx, *parsed.Items, res.Sources, seenURLs, active, now)
	retiredItems := retirements(active, items, replaces, parsed.Duplicates, now)

	var maxValidUntil *time.Time
	var statedCount, estimatedCount, defaultCount, keyDateCount int
	for _, it := range items {
		maxValidUntil = later(maxValidUntil, it.LastValidUntil())
		if it.KeyDate != nil {
			keyDateCount++
		}
		switch it.ValidityBasis {
		case validity.BasisStated:
			statedCount++
		case validity.BasisEstimated:
			estimatedCount++
		case validity.BasisDefault:
			defaultCount++
		}
	}

	var retired []string
	for _, a := range retiredItems {
		log.Info("retiring active item", "ref", a.Ref, "headline", a.Headline, "copies", a.copies)
		retired = append(retired, a.copies...)
		// Readers load editions by maxValidUntil. This edition must stay loaded for as
		// long as the items it hides, or they would come back.
		maxValidUntil = later(maxValidUntil, a.lastEnd)
	}

	createdAt := now.UTC()
	ed := store.Edition{
		EditionID:      id,
		Status:         store.StatusReady,
		CreatedAt:      createdAt,
		WindowStart:    start.UTC(),
		WindowEnd:      end.UTC(),
		Provider:       c.opts.Provider,
		Model:          c.opts.Model,
		InputTokens:    usage.InputTokens,
		OutputTokens:   usage.OutputTokens,
		ThinkingTokens: usage.ThinkingTokens,
		SearchQueries:  nonNil(res.SearchQueries),
		Attempts:       attempts,
		Items:          items,
		MaxValidUntil:  maxValidUntil,
		Retired:        retired,
		ExpireAt:       validity.ExpireAt(createdAt, maxValidUntil, store.TTL),
	}
	if len(items) == 0 {
		ed.Status = store.StatusEmpty
	}

	log.Info("edition built",
		"editionId", id, "status", ed.Status, "items", len(items),
		"verified", countVerified(items), "attempts", attempts,
		"validityStated", statedCount, "validityEstimated", estimatedCount, "validityDefault", defaultCount, "keyDates", keyDateCount, "active", len(active), "retired", len(retiredItems),
		"inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens,
		"thinkingTokens", usage.ThinkingTokens, "searchQueries", len(res.SearchQueries))

	if c.opts.DryRun {
		return &Outcome{Edition: &ed}, nil
	}
	if err := c.store.CreateEdition(ctx, ed); err != nil {
		if errors.Is(err, store.ErrAlreadyExists) {
			log.Info("edition was created by another run; keeping it", "editionId", id)
			return &Outcome{Skipped: true}, nil
		}
		return nil, err
	}
	return &Outcome{Edition: &ed, Written: true}, nil
}

func (c *Collector) renderPrompt(d promptData) (string, error) {
	var buf bytes.Buffer
	if err := c.tmpl.Execute(&buf, d); err != nil {
		return "", fmt.Errorf("render prompt: %w", err)
	}
	return buf.String(), nil
}

var validCategories = map[string]bool{
	store.CategoryWeatherWarning: true, store.CategoryTransport: true,
	store.CategoryLiving: true, store.CategoryVisa: true,
	store.CategoryEvent: true, store.CategoryOther: true,
}

// buildItems turns model items into stored items: it resolves and normalizes
// URLs, marks a URL as verified only when it is among the grounding sources,
// drops items already published or repeated in this run, enforces the length
// limits, sorts by priority and keeps at most MaxItems. It also returns, by item
// ID, the refs of the active topics each item replaces.
func (c *Collector) buildItems(ctx context.Context, raws []rawItem, sources []gemini.Source, seenURLs map[string]bool, active []*activeItem, now time.Time) ([]store.Item, map[string][]string) {
	log := c.opts.Logger
	grounded := map[string]string{} // normalized URL -> source title
	for _, s := range sources {
		if n := urlnorm.Normalize(s.URI); n != "" {
			grounded[n] = s.Title
		}
	}

	activeRefs := map[string]bool{}
	for _, a := range active {
		activeRefs[a.Ref] = true
	}
	replaces := map[string][]string{}

	type ranked struct {
		item  store.Item
		order int
	}
	var out []ranked
	seenIDs := map[string]bool{}
	thisRun := map[string]bool{}

	for i, r := range raws {
		headline, cutH := textlimit.Fit(r.Headline, textlimit.Headline)
		lead, cutL := textlimit.Fit(r.Lead, textlimit.Lead)
		detail, cutD := textlimit.Fit(r.Detail, textlimit.Detail)
		if headline == "" || lead == "" {
			log.Warn("dropping item without headline or lead", "index", i)
			continue
		}
		if cutH || cutL || cutD {
			log.Info("shortened item text to fit limits", "index", i, "headline", cutH, "lead", cutL, "detail", cutD)
		}

		raw := strings.TrimSpace(r.URL)
		resolvedFromGrounding := false
		if gemini.IsGroundingRedirect(raw) {
			resolved := c.gen.ResolveRedirect(ctx, raw)
			if resolved != raw && !gemini.IsGroundingRedirect(resolved) {
				// A grounding redirect that resolves to an external URL proves it came
				// from Google Search grounding even when the API omits groundingMetadata
				// on JSON-only responses.
				resolvedFromGrounding = true
			}
			raw = resolved
		}
		norm := urlnorm.Normalize(raw)
		title, verified := grounded[norm]
		if !verified && resolvedFromGrounding && norm != "" {
			verified = true
		}
		if norm != "" && !verified {
			log.Info("URL not in grounding sources; storing without URL", "index", i, "url", norm)
		}
		if !verified {
			norm = ""
		}
		var refs []string
		for _, ref := range r.Replaces {
			if activeRefs[ref] {
				refs = append(refs, ref)
			}
		}
		// A page may be updated in place, so an item that replaces an active one may
		// reuse a published URL.
		if norm != "" && ((len(refs) == 0 && !isMetEireannURL(norm) && seenURLs[norm]) || thisRun[norm]) {
			log.Info("dropping item already published or repeated", "index", i, "url", norm)
			continue
		}

		category := strings.ToLower(strings.TrimSpace(r.Category))
		if !validCategories[category] {
			category = store.CategoryOther
		}
		priority := r.Priority
		if priority < 1 || priority > 4 {
			priority = 4
		}
		source := strings.TrimSpace(r.Source)
		if source == "" {
			source = title
		}
		if source == "" && norm != "" {
			if u, err := url.Parse(norm); err == nil {
				source = u.Hostname()
			}
		}

		validUntil, validityBasis := validity.Resolve(r.ValidUntil, r.ValidityBasis, now, c.opts.Location)
		keyDate, keyDateEnd, err := validity.ResolveKeyDate(r.KeyDate, headline+"\n"+lead+"\n"+detail, c.opts.Location)
		if err != nil {
			log.Warn("storing item without key date", "index", i, "error", err)
		}
		var prevEnd time.Time
		if !keyDateEnd.IsZero() {
			// The item stays listed exactly as long as the date shown on it.
			prevEnd = validity.Cap(keyDateEnd, now)
			validUntil, validityBasis = prevEnd, validity.BasisStated
		}
		followUps := c.buildFollowUps(i, r.FollowUps, prevEnd, now)

		it := store.Item{
			Priority: int64(priority), Category: category, Source: source,
			URL: norm, URLVerified: norm != "",
			Headline: headline, Lead: lead, Detail: detail,
			ValidUntil: validUntil, ValidityBasis: validityBasis,
			KeyDate: keyDate, FollowUps: followUps,
		}
		promoteUnendedPeriod(&it, now)
		if len(it.FollowUps) > maxFollowUps {
			log.Warn("dropping extra follow-ups beyond limit", "index", i, "limit", maxFollowUps, "dropped", len(it.FollowUps)-maxFollowUps)
			it.FollowUps = it.FollowUps[:maxFollowUps]
		}

		it.ID = urlnorm.ItemID(norm, it.Headline)
		if seenIDs[it.ID] {
			continue
		}
		seenIDs[it.ID] = true
		if norm != "" {
			thisRun[norm] = true
		}
		replaces[it.ID] = refs

		out = append(out, ranked{order: i, item: it})
	}

	sort.SliceStable(out, func(a, b int) bool {
		if out[a].item.Priority != out[b].item.Priority {
			return out[a].item.Priority < out[b].item.Priority
		}
		return out[a].order < out[b].order
	})
	if len(out) > c.opts.MaxItems {
		out = out[:c.opts.MaxItems]
	}
	items := make([]store.Item, 0, len(out))
	for _, r := range out {
		items = append(items, r.item)
	}
	return items, replaces
}

// buildFollowUps validates the later periods of item index. Each needs a stated
// end after the period before it, because that end is what triggers the switch.
func (c *Collector) buildFollowUps(index int, raws []rawFollowUp, prevEnd, now time.Time) []store.FollowUp {
	var out []store.FollowUp
	for _, r := range raws {
		headline, _ := textlimit.Fit(r.Headline, textlimit.Headline)
		lead, _ := textlimit.Fit(r.Lead, textlimit.Lead)
		detail, _ := textlimit.Fit(r.Detail, textlimit.Detail)
		keyDate, end, err := validity.ResolveKeyDate(r.KeyDate, headline+"\n"+lead+"\n"+detail, c.opts.Location)
		end = validity.Cap(end, now)
		if err != nil || headline == "" || lead == "" || prevEnd.IsZero() || !end.After(prevEnd) {
			c.opts.Logger.Warn("dropping follow-up without text or a later end date", "index", index, "headline", headline, "error", err)
			continue
		}
		out = append(out, store.FollowUp{Headline: headline, Lead: lead, Detail: detail, ValidUntil: end, KeyDate: keyDate})
		prevEnd = end
	}
	return out
}

// promoteUnendedPeriod advances it to its first period ending after now when
// the initial period has already ended and a later follow-up is still active.
func promoteUnendedPeriod(it *store.Item, now time.Time) {
	if it.ValidUntil.After(now) {
		return
	}
	for i, fu := range it.FollowUps {
		if fu.ValidUntil.After(now) {
			it.Headline, it.Lead, it.Detail = fu.Headline, fu.Lead, fu.Detail
			it.ValidUntil, it.ValidityBasis = fu.ValidUntil, validity.BasisStated
			it.KeyDate = fu.KeyDate
			if rest := it.FollowUps[i+1:]; len(rest) > 0 {
				it.FollowUps = rest
			} else {
				it.FollowUps = nil
			}
			return
		}
	}
}

// later returns the later of cur and t. A nil cur counts as earlier.
func later(cur *time.Time, t time.Time) *time.Time {
	if cur != nil && !t.After(*cur) {
		return cur
	}
	return &t
}

func countVerified(items []store.Item) int {
	n := 0
	for _, it := range items {
		if it.URLVerified {
			n++
		}
	}
	return n
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// isMetEireannURL reports whether raw points to met.ie or one of its subdomains.
// Met Éireann reuses the same URLs for updated forecasts and warnings, so past
// editions must not block them.
func isMetEireannURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "met.ie" || strings.HasSuffix(host, ".met.ie")
}
