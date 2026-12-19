// Package gemini calls the Gemini REST API with Google Search grounding.
package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultBaseURL          = "https://generativelanguage.googleapis.com/v1beta/models"
	defaultRedirectTimeout  = 5 * time.Second
	maxResponseBytes        = 10 << 20 // 10 MiB
	groundingRedirectPrefix = "vertexaisearch.cloud.google.com/grounding-api-redirect/"
)

// Source is one web page that Google Search grounding returned.
// URI is already resolved from the grounding redirect to the article URL when possible.
type Source struct {
	Title string
	URI   string
}

// Usage is the token usage reported by the API for one call.
type Usage struct {
	InputTokens    int64
	OutputTokens   int64 // excludes thinking tokens
	ThinkingTokens int64
}

// Add returns the sum of u and o.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:    u.InputTokens + o.InputTokens,
		OutputTokens:   u.OutputTokens + o.OutputTokens,
		ThinkingTokens: u.ThinkingTokens + o.ThinkingTokens,
	}
}

// Result is the outcome of one grounded generateContent call.
type Result struct {
	Text          string
	Sources       []Source
	SearchQueries []string
	Usage         Usage
}

// Option configures a Client.
type Option func(*Client)

// WithBaseURL overrides the API base URL (for tests).
func WithBaseURL(raw string) Option {
	return func(c *Client) {
		if s := strings.TrimRight(strings.TrimSpace(raw), "/"); s != "" {
			c.baseURL = s
		}
	}
}

// WithHTTPClient overrides the HTTP client used for API calls.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithRedirectClient overrides the HTTP client used to resolve grounding redirects.
func WithRedirectClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.redirectClient = hc
		}
	}
}

// Client is a minimal Gemini REST client with Google Search grounding enabled.
type Client struct {
	apiKey          string
	model           string
	thinkingLevel   string
	maxOutputTokens int
	baseURL         string
	httpClient      *http.Client
	redirectClient  *http.Client
}

// NewClient creates a client. thinkingLevel may be "" to leave it unset.
func NewClient(apiKey, model, thinkingLevel string, maxOutputTokens int, timeout time.Duration, opts ...Option) *Client {
	c := &Client{
		apiKey:          apiKey,
		model:           model,
		thinkingLevel:   thinkingLevel,
		maxOutputTokens: maxOutputTokens,
		baseURL:         defaultBaseURL,
		httpClient:      &http.Client{Timeout: timeout},
		redirectClient: &http.Client{
			Timeout: defaultRedirectTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

type generateRequest struct {
	Contents         []content         `json:"contents"`
	Tools            []tool            `json:"tools"`
	GenerationConfig *generationConfig `json:"generationConfig,omitempty"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type part struct {
	Text string `json:"text"`
}

type tool struct {
	GoogleSearch *struct{} `json:"google_search,omitempty"`
}

type generationConfig struct {
	MaxOutputTokens int             `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *thinkingConfig `json:"thinkingConfig,omitempty"`
}

type thinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

type generateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason      string `json:"finishReason"`
		GroundingMetadata struct {
			WebSearchQueries []string `json:"webSearchQueries"`
			GroundingChunks  []struct {
				Web *struct {
					URI   string `json:"uri"`
					Title string `json:"title"`
				} `json:"web"`
			} `json:"groundingChunks"`
		} `json:"groundingMetadata"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int64 `json:"promptTokenCount"`
		CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int64 `json:"thoughtsTokenCount"`
		ToolUsePromptTokens  int64 `json:"toolUsePromptTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// Generate sends prompt with the google_search tool and returns the text, the
// resolved grounding sources, the search queries and the token usage. Usage is
// returned even when the response has no usable text, so retries can be counted.
func (c *Client) Generate(ctx context.Context, prompt string) (*Result, error) {
	if c.apiKey == "" {
		return nil, errors.New("gemini: API key is empty")
	}
	reqBody := generateRequest{
		Contents: []content{{Role: "user", Parts: []part{{Text: prompt}}}},
		Tools:    []tool{{GoogleSearch: &struct{}{}}},
	}
	gc := &generationConfig{MaxOutputTokens: c.maxOutputTokens}
	if c.thinkingLevel != "" {
		gc.ThinkingConfig = &thinkingConfig{ThinkingLevel: c.thinkingLevel}
	}
	reqBody.GenerationConfig = gc

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("gemini: marshal request: %w", err)
	}
	endpoint := fmt.Sprintf("%s/%s:generateContent", c.baseURL, url.PathEscape(c.model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("gemini: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gemini: call API: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("gemini: read response: %w", err)
	}

	var parsed generateResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("gemini: decode response (status %d): %w", resp.StatusCode, err)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("gemini: API error %d %s: %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gemini: status %d: %s", resp.StatusCode, truncate(string(respBody), 500))
	}

	res := &Result{Usage: Usage{
		InputTokens:    parsed.UsageMetadata.PromptTokenCount + parsed.UsageMetadata.ToolUsePromptTokens,
		OutputTokens:   parsed.UsageMetadata.CandidatesTokenCount,
		ThinkingTokens: parsed.UsageMetadata.ThoughtsTokenCount,
	}}
	if len(parsed.Candidates) == 0 {
		return res, errors.New("gemini: no candidates in response")
	}
	cand := parsed.Candidates[0]
	var sb strings.Builder
	for _, p := range cand.Content.Parts {
		if !p.Thought {
			sb.WriteString(p.Text)
		}
	}
	res.Text = strings.TrimSpace(sb.String())
	res.SearchQueries = cand.GroundingMetadata.WebSearchQueries

	seen := map[string]bool{}
	for _, ch := range cand.GroundingMetadata.GroundingChunks {
		if ch.Web == nil || ch.Web.URI == "" {
			continue
		}
		resolved := c.ResolveRedirect(ctx, ch.Web.URI)
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		res.Sources = append(res.Sources, Source{Title: ch.Web.Title, URI: resolved})
	}

	if res.Text == "" {
		return res, fmt.Errorf("gemini: empty text (finishReason=%s)", cand.FinishReason)
	}
	return res, nil
}

// ResolveRedirect turns a grounding redirect URL into the article URL by reading
// the Location header. Other URLs, and failures, return raw unchanged.
func (c *Client) ResolveRedirect(ctx context.Context, raw string) string {
	if !IsGroundingRedirect(raw) {
		return raw
	}
	rctx, cancel := context.WithTimeout(ctx, defaultRedirectTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, raw, nil)
	if err != nil {
		return raw
	}
	resp, err := c.redirectClient.Do(req)
	if err != nil {
		return raw
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
		return loc
	}
	return raw
}

// IsGroundingRedirect reports whether raw is a Gemini grounding redirect URL.
func IsGroundingRedirect(raw string) bool {
	return strings.Contains(raw, groundingRedirectPrefix)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
