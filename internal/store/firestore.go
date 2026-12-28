package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Firestore implements Store with the Firestore REST API (v1).
//
// It uses plain net/http instead of the Go SDK to keep the module free of
// heavy dependencies. Credentials come from the Cloud Run metadata server, or
// from FIRESTORE_ACCESS_TOKEN for local runs
// (export FIRESTORE_ACCESS_TOKEN=$(gcloud auth print-access-token)).
type Firestore struct {
	baseURL    string // .../projects/{p}/databases/{d}/documents
	httpClient *http.Client
	tokens     tokenSource
}

const (
	firestoreHost      = "https://firestore.googleapis.com/v1"
	editionsCollection = "editions"
	metadataTokenURL   = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
)

// FirestoreOption configures a Firestore store.
type FirestoreOption func(*Firestore)

// WithFirestoreEndpoint overrides the API host (for tests).
func WithFirestoreEndpoint(host string) FirestoreOption {
	return func(f *Firestore) { f.baseURL = strings.TrimRight(host, "/") + f.baseURL[len(firestoreHost):] }
}

// WithStaticToken uses a fixed access token (for tests and local runs).
func WithStaticToken(tok string) FirestoreOption {
	return func(f *Firestore) { f.tokens = staticToken(tok) }
}

// NewFirestore returns a store for databaseID in projectID.
func NewFirestore(projectID, databaseID string, opts ...FirestoreOption) *Firestore {
	f := &Firestore{
		baseURL: fmt.Sprintf("%s/projects/%s/databases/%s/documents",
			firestoreHost, url.PathEscape(projectID), url.PathEscape(databaseID)),
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
	if tok := strings.TrimSpace(os.Getenv("FIRESTORE_ACCESS_TOKEN")); tok != "" {
		f.tokens = staticToken(tok)
	} else {
		f.tokens = &metadataToken{client: &http.Client{Timeout: 10 * time.Second}}
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

// EditionExists implements Store.
func (f *Firestore) EditionExists(ctx context.Context, id string) (bool, error) {
	status, body, err := f.do(ctx, http.MethodGet, f.baseURL+"/"+editionsCollection+"/"+url.PathEscape(id), nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, apiError("get edition "+id, status, body)
	}
}

// RecentEditions implements Store.
func (f *Firestore) RecentEditions(ctx context.Context, n int) ([]Edition, error) {
	if n <= 0 {
		return nil, nil
	}
	return f.queryEditions(ctx, map[string]any{
		"from":    []any{map[string]any{"collectionId": editionsCollection}},
		"orderBy": []any{map[string]any{"field": map[string]any{"fieldPath": "createdAt"}, "direction": "DESCENDING"}},
		"limit":   n,
	})
}

// maxActiveEditions bounds ActiveEditions (90 days x 3 editions a day, rounded up).
const maxActiveEditions = 300

// ActiveEditions implements Store. Firestore must order by the filtered field, so
// the result is sorted here.
func (f *Firestore) ActiveEditions(ctx context.Context, now time.Time) ([]Edition, error) {
	field := map[string]any{"fieldPath": "maxValidUntil"}
	editions, err := f.queryEditions(ctx, map[string]any{
		"from": []any{map[string]any{"collectionId": editionsCollection}},
		"where": map[string]any{"fieldFilter": map[string]any{
			"field": field, "op": "GREATER_THAN",
			"value": map[string]any{"timestampValue": now.UTC().Format(time.RFC3339Nano)},
		}},
		"orderBy": []any{map[string]any{"field": field, "direction": "ASCENDING"}},
		"limit":   maxActiveEditions,
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(editions, func(a, b int) bool { return editions[a].CreatedAt.After(editions[b].CreatedAt) })
	return editions, nil
}

func (f *Firestore) queryEditions(ctx context.Context, query map[string]any) ([]Edition, error) {
	status, body, err := f.do(ctx, http.MethodPost, f.baseURL+":runQuery", map[string]any{"structuredQuery": query})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError("list editions", status, body)
	}
	var rows []struct {
		Document *struct {
			Name   string           `json:"name"`
			Fields map[string]value `json:"fields"`
		} `json:"document"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("firestore: decode query result: %w", err)
	}
	var out []Edition
	for _, r := range rows {
		if r.Document == nil {
			continue // a row with only readTime
		}
		e, err := decodeEdition(r.Document.Fields)
		if err != nil {
			return nil, fmt.Errorf("firestore: decode %s: %w", r.Document.Name, err)
		}
		out = append(out, e)
	}
	return out, nil
}

// CreateEdition implements Store.
func (f *Firestore) CreateEdition(ctx context.Context, e Edition) error {
	endpoint := f.baseURL + "/" + editionsCollection + "?documentId=" + url.QueryEscape(e.EditionID)
	status, body, err := f.do(ctx, http.MethodPost, endpoint, map[string]any{"fields": encodeEdition(e)})
	if err != nil {
		return err
	}
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusConflict:
		return ErrAlreadyExists
	default:
		return apiError("create edition "+e.EditionID, status, body)
	}
}

func (f *Firestore) do(ctx context.Context, method, endpoint string, payload any) (int, []byte, error) {
	tok, err := f.tokens.Token(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("firestore: get access token: %w", err)
	}
	var rdr io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("firestore: marshal request: %w", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rdr)
	if err != nil {
		return 0, nil, fmt.Errorf("firestore: create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("firestore: %s %s: %w", method, endpoint, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("firestore: read response: %w", err)
	}
	return resp.StatusCode, body, nil
}

func apiError(op string, status int, body []byte) error {
	msg := string(body)
	if len(msg) > 500 {
		msg = msg[:500] + "..."
	}
	return fmt.Errorf("firestore: %s: status %d: %s", op, status, msg)
}

// --- credentials ---

type tokenSource interface {
	Token(ctx context.Context) (string, error)
}

type staticToken string

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }

// metadataToken fetches and caches the service account token on Cloud Run.
type metadataToken struct {
	client *http.Client
	mu     sync.Mutex
	tok    string
	exp    time.Time
}

func (m *metadataToken) Token(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tok != "" && time.Now().Before(m.exp.Add(-time.Minute)) {
		return m.tok, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataTokenURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := m.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata server (set FIRESTORE_ACCESS_TOKEN when running locally): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("metadata server: status %d: %s", resp.StatusCode, b)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", fmt.Errorf("metadata server: decode token: %w", err)
	}
	if t.AccessToken == "" {
		return "", errors.New("metadata server: empty token")
	}
	m.tok, m.exp = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second)
	return m.tok, nil
}
