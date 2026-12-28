# ireland-news-collector

A Cloud Run job that collects and summarizes everyday Ireland news in a single pass using Gemini (with Google Search grounding) and saves the result as an "edition" in Firestore. The Bluesky and Threads bots read from these saved editions to post updates, avoiding per-bot LLM calls and reducing token usage.

## How It Works

1. Determines the edition ID in Dublin time (e.g., `2026-12-19-am` before noon, `-noon` for 12:00–17:59, or `-pm` from 18:00). If an edition with the same ID already exists, the job exits without calling the LLM.
2. Reads recent editions (default: 10 editions, ~3 days) to determine the target time window (from the previous end time up to now, capped at 24 hours) and collect previously published headlines and URLs. Also reads every edition with a still-active item, so that the model can replace outdated items and report duplicates.
3. Calls Gemini once with the Google Search tool enabled to select and summarize up to 8 items, returned as JSON. If the response format is invalid, retries up to 3 times (API errors fail the job so Cloud Run's retry policy handles them).
4. Resolves search redirect URLs to canonical article URLs and normalizes them (stripping tracking parameters such as `utm_*` and fragments). URLs not backed by search grounding (`groundingChunks`) are cleared and marked `urlVerified=false`. Previously published or still-active URLs (unless replacing an active item) and duplicates within the same run are removed.
5. Enforces length limits—15 characters for headlines, 55 for summaries, and 125 for details (counted by both grapheme clusters and runes)—parses per-item validity (`validUntil` in Dublin time, stored as UTC with `validityBasis` of `stated`, `estimated`, or `default`, capped at 90 days) and the optional `keyDate` shown to readers (kept only when its date also appears in the item text; its end then sets `validUntil`), keeps up to three later periods of the same topic as `followUps` (promoting the first unended period if the initial period has already passed), sorts items by `priority`, computes `maxValidUntil` and `expireAt` (the later of 30 days after creation and 1 day after `maxValidUntil`), and saves the result to `editions/{editionId}`. `retired` lists older active items that an active item in this edition replaces or that duplicate another one; the dashboard hides them and the older editions stay unchanged. If there are 0 items, saves with `status: empty` and omits `maxValidUntil` unless it retires items.

The stored schema is defined in [`internal/store/model.go`](internal/store/model.go) and matches Section 6 of the design doc.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `GEMINI_API_KEY` | (required) | Gemini API key |
| `GCP_PROJECT_ID` | (required; optional if `DRY_RUN=true`) | GCP project ID for Firestore |
| `GEMINI_MODEL` | `gemini-helium` | Model to use |
| `LLM_PROVIDER` | `gemini` | Currently only `gemini` is supported |
| `FIRESTORE_DATABASE_ID` | `ireland-news` | Named Firestore database ID |
| `TIMEZONE` | `Europe/Dublin` | Timezone used for edition IDs and target window display |
| `PROMPTS_DIR` | `prompts` | Directory containing prompts (`/prompts` inside the container) |
| `MAX_ITEMS` | `8` | Maximum number of items per edition (1–8) |
| `LOOKBACK_EDITIONS` | `10` | Number of past editions used for deduplication |
| `THINKING_LEVEL` | `low` | Set to `none` to omit |
| `MAX_OUTPUT_TOKENS` | `32768` | Combined upper limit for thinking and output tokens |
| `LLM_TIMEOUT` | `120s` | Timeout per API call |
| `MAX_ATTEMPTS` | `3` | Total attempts including retries on malformed output |
| `DRY_RUN` | `false` | If `true`, skips saving and logs the result instead |
| `FIRESTORE_ACCESS_TOKEN` | (none) | For local runs; on Cloud Run, the metadata server token is used |

## Running Locally

```sh
go test ./...

# Verify Gemini output only, without touching Firestore
GEMINI_API_KEY=... DRY_RUN=true go run ./cmd/collector

# Read past editions from the production database without writing
GEMINI_API_KEY=... GCP_PROJECT_ID=<project-id> DRY_RUN=true \
FIRESTORE_ACCESS_TOKEN=$(gcloud auth print-access-token) go run ./cmd/collector
```

## Deployment

Pushing to `main` triggers Cloud Build to run tests, build the container image, and update the `ireland-news-collector` Cloud Run job (`europe-west1`). The job, scheduler (7:00, 13:00, and 19:00 Dublin time), service account, and IAM permissions are provisioned via `renbaitter-terraform`. Until the Cloud Build trigger and job exist, pushing will not deploy anything.

## Notes

- Firestore is accessed via its REST API rather than the official SDK; the only external dependency is `github.com/rivo/uniseg`.
- `gemini-helium` is a newly released model. If the exact model ID differs, override it via `GEMINI_MODEL`.
