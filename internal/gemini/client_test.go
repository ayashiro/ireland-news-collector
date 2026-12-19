package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGenerateSendsSearchToolAndParsesResponse(t *testing.T) {
	var redirectHits int
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits++
		w.Header().Set("Location", "https://www.rte.ie/news/article")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()
	redirectURL := redirect.URL + "/vertexaisearch.cloud.google.com/grounding-api-redirect/abc"

	var got map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "key" || !strings.HasSuffix(r.URL.Path, "/gemini-helium:generateContent") {
			t.Errorf("bad request: %s %v", r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, `{
		  "candidates":[{"content":{"parts":[{"text":"thinking...","thought":true},{"text":"{\"items\":[]}"}]},
		    "finishReason":"STOP",
		    "groundingMetadata":{"webSearchQueries":["dublin news"],
		      "groundingChunks":[{"web":{"uri":"`+redirectURL+`","title":"rte.ie"}},{"web":{"uri":"`+redirectURL+`","title":"rte.ie"}}]}}],
		  "usageMetadata":{"promptTokenCount":10,"toolUsePromptTokenCount":5,"candidatesTokenCount":7,"thoughtsTokenCount":3}}`)
	}))
	defer api.Close()

	c := NewClient("key", "gemini-helium", "low", 32768, 5*time.Second, WithBaseURL(api.URL))
	res, err := c.Generate(context.Background(), "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"items":[]}` {
		t.Errorf("thought parts must be excluded, got %q", res.Text)
	}
	if len(res.Sources) != 1 || res.Sources[0].URI != "https://www.rte.ie/news/article" {
		t.Errorf("sources not resolved/deduped: %+v", res.Sources)
	}
	if res.Usage != (Usage{InputTokens: 15, OutputTokens: 7, ThinkingTokens: 3}) {
		t.Errorf("usage: %+v", res.Usage)
	}
	if len(res.SearchQueries) != 1 {
		t.Errorf("queries: %v", res.SearchQueries)
	}
	tools, _ := got["tools"].([]any)
	if len(tools) != 1 || !strings.Contains(mustJSON(tools[0]), "google_search") {
		t.Errorf("google_search tool missing: %v", got["tools"])
	}
	gc := mustJSON(got["generationConfig"])
	if !strings.Contains(gc, `"maxOutputTokens":32768`) || !strings.Contains(gc, `"thinkingLevel":"low"`) || strings.Contains(gc, "temperature") {
		t.Errorf("generationConfig: %s", gc)
	}
}

func TestGenerateReturnsUsageOnEmptyText(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":4}}`)
	}))
	defer api.Close()
	res, err := NewClient("key", "m", "", 1024, time.Second, WithBaseURL(api.URL)).Generate(context.Background(), "p")
	if err == nil || res == nil || res.Usage.InputTokens != 4 {
		t.Fatalf("want error with usage, got %+v %v", res, err)
	}
}

func TestGenerateAPIErrorReturnsNilResult(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)
	}))
	defer api.Close()
	res, err := NewClient("key", "m", "", 1024, time.Second, WithBaseURL(api.URL)).Generate(context.Background(), "p")
	if err == nil || res != nil {
		t.Fatalf("want nil result and error, got %+v %v", res, err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
