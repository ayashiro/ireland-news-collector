package collect

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// rawItem is one item as the model returns it.
type rawItem struct {
	Priority      int             `json:"priority"`
	Category      string          `json:"category"`
	Source        string          `json:"source"`
	URL           string          `json:"url"`
	Headline      string          `json:"headline"`
	Lead          string          `json:"lead"`
	Detail        string          `json:"detail"`
	ValidUntil    json.RawMessage `json:"validUntil"`
	ValidityBasis json.RawMessage `json:"validityBasis"`
	KeyDate       json.RawMessage `json:"keyDate"`
	Replaces      []string        `json:"replaces"`
	FollowUps     []rawFollowUp   `json:"followUps"`
}

// rawFollowUp is a later period of an item.
type rawFollowUp struct {
	Headline string          `json:"headline"`
	Lead     string          `json:"lead"`
	Detail   string          `json:"detail"`
	KeyDate  json.RawMessage `json:"keyDate"`
}

// rawDuplicate says that the active topic Ref repeats the active topic Keep.
type rawDuplicate struct {
	Ref  string `json:"ref"`
	Keep string `json:"keep"`
}

type rawResponse struct {
	Items      *[]rawItem     `json:"items"`
	Duplicates []rawDuplicate `json:"duplicates"`
}

// parseResponse extracts the JSON object from the model text. It accepts a bare
// object, an object inside ```json fences, or an object surrounded by prose.
// An object without an "items" array is a format error; an empty array is valid.
func parseResponse(text string) (*rawResponse, error) {
	obj := extractJSONObject(text)
	if obj == "" {
		return nil, errors.New("no JSON object in model output")
	}
	var r rawResponse
	if err := json.Unmarshal([]byte(obj), &r); err != nil {
		return nil, fmt.Errorf("invalid JSON in model output: %w", err)
	}
	if r.Items == nil {
		return nil, errors.New(`model output has no "items" array`)
	}
	return &r, nil
}

// extractJSONObject returns the first balanced {...} block in s, ignoring braces
// inside JSON strings. It returns "" when there is none.
func extractJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	for start >= 0 {
		depth, inStr, esc := 0, false, false
		for i := start; i < len(s); i++ {
			ch := s[i]
			if inStr {
				switch {
				case esc:
					esc = false
				case ch == '\\':
					esc = true
				case ch == '"':
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[start : i+1]
				}
			}
		}
		next := strings.IndexByte(s[start+1:], '{')
		if next < 0 {
			return ""
		}
		start += 1 + next
	}
	return ""
}
