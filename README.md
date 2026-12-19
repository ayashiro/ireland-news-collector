# ireland-news-collector

アイルランドの生活ニュースを Gemini（Google 検索付き）で1回だけ集めて要約し、Firestore に「エディション」として保存する Cloud Run ジョブです。Bluesky と Threads のボットは、ここに保存された記事を読んで投稿します。ボットごとに LLM を呼ばないので、トークンの使用量が減ります。

## 動き

1. Dublin 時間で、エディション ID（例: `2026-12-19-am`、正午以降は `-pm`）を決める。同じ ID が保存済みなら、LLM を呼ばずに終了する。
2. 直近のエディション（既定は4つ、48時間分）を読み、対象期間（前回の終了時刻から今まで、最長24時間）と、投稿済みの見出し・URL を集める。
3. Gemini を Google 検索ツール付きで1回呼び、最大8件を選んで要約させる。結果は JSON で受け取る。形式が不正なら最大3回まで呼び直す（API エラーはジョブを失敗させ、Cloud Run の再試行に任せる）。
4. 検索結果のリダイレクト URL を記事 URL に変換して正規化する（`utm_*` などの計測用パラメータやフラグメントを除く）。検索の根拠（`groundingChunks`）にない URL は空にし、`urlVerified=false` にする。投稿済みの URL と、同じ回で重複した URL は除く。
5. 見出し15文字、要点55文字、補足125文字に収める（書記素数とルーン数の両方で数える）。priority の順に並べ、`editions/{editionId}` に保存する。記事が0件なら `status: empty` で保存する。

保存する形式は [`internal/store/model.go`](internal/store/model.go) にあります。設計書の6章と同じです。

## 環境変数

| 変数 | 既定値 | 説明 |
|---|---|---|
| `GEMINI_API_KEY` | （必須） | Gemini API のキー |
| `GCP_PROJECT_ID` | （必須、`DRY_RUN=true` なら省略可） | Firestore のプロジェクト |
| `GEMINI_MODEL` | `gemini-helium` | 使うモデル |
| `LLM_PROVIDER` | `gemini` | 今は `gemini` だけ対応 |
| `FIRESTORE_DATABASE_ID` | `ireland-news` | 名前付きデータベース |
| `TIMEZONE` | `Europe/Dublin` | エディション ID と対象期間の表示に使う |
| `PROMPTS_DIR` | `prompts` | プロンプトのフォルダ（コンテナ内は `/prompts`） |
| `MAX_ITEMS` | `8` | 1エディションの最大件数（1〜8） |
| `LOOKBACK_EDITIONS` | `4` | 重複除外に使う過去エディション数 |
| `THINKING_LEVEL` | `low` | `none` で指定しない |
| `MAX_OUTPUT_TOKENS` | `32768` | 思考と出力の合計の上限 |
| `LLM_TIMEOUT` | `120s` | 1回の API 呼び出しのタイムアウト |
| `MAX_ATTEMPTS` | `3` | 形式不正時の再試行を含む呼び出し回数 |
| `DRY_RUN` | `false` | `true` なら保存せず、結果をログに出す |
| `FIRESTORE_ACCESS_TOKEN` | （なし） | ローカル実行用。Cloud Run ではメタデータサーバーのトークンを使う |

## ローカルで試す

```sh
go test ./...

# Firestore を使わずに、Gemini の結果だけ確認する
GEMINI_API_KEY=... DRY_RUN=true go run ./cmd/collector

# 本番のデータベースから過去分を読んで確認する（書き込みはしない）
GEMINI_API_KEY=... GCP_PROJECT_ID=<project-id> DRY_RUN=true \
FIRESTORE_ACCESS_TOKEN=$(gcloud auth print-access-token) go run ./cmd/collector
```

## デプロイ

`main` に push すると、Cloud Build がテスト、イメージのビルド、ジョブ `ireland-news-collector`（europe-west1）の更新を行います。ジョブ、スケジューラ（Dublin 時間 7:30 と 19:30）、サービスアカウント、権限は `renbaitter-terraform` で作ります。Cloud Build のトリガーとジョブができるまでは、push しても何もデプロイされません。

## 補足

- Firestore は公式 SDK ではなく REST API で呼んでいます。依存ライブラリは `github.com/rivo/uniseg` だけです。
- `gemini-helium` は公開されたばかりのモデルです。正確なモデル ID が違う場合は `GEMINI_MODEL` で変えてください。
