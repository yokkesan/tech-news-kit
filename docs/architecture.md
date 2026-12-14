# システム設計

## 処理フロー

```mermaid
flowchart LR
    Sources["公開情報源"] --> Collector["GitHub Actionsで収集"]
    Collector --> Data["daily-news-data の日次JSON"]
    Collector --> Summary["main の収集サマリー"]
    Data --> Generate["Goで日次データを検証しCodexで一次情報を確認"]
    CLI["Go CLIとCodexスキル"] --> Generate
    Web["ローカルWebエディター"] --> Generate
    Generate --> Reports["共有の reports/"]
    Reports --> Playback["Goで読み上げ・停止"]
    Web --> Reports
    CLI --> Reports
    Reports -->|手動送信| Queue["report-submissions"]
    Queue -->|夜間に検証・マージ| Main["main の reports/"]
    Summary --> Web
    Data --> Web
```

`generate-batch` とWebの生成は同じGo関数を呼び、日次JSONの対象期間と識別子を引き継ぎます。Codexスキルによる手動生成は、`collect` の結果と一次情報を確認したJSONを `report` に渡します。どちらも同じ重要度・掲載履歴・重複判定を使います。[入力と掲載の基準](../.agents/skills/tech-news-report/references/verified-input.md)

## 保存と競合

| データ | 保存先 | 扱い |
| --- | --- | --- |
| レポート | `reports/YYYY-MM-DD_HHmmss[_NNN].md` | JSTの生成日時と同秒時の連番。既存ファイルをそのまま表示・編集・送信できます。 |
| 読み上げ原稿・音声 | `narration/`、`audio/` | ローカルのみ。 `read` はレポートを指定すれば現在のMarkdownを使用します。 |
| 作業データ | `.work/` | 入力JSON、処理済み識別子、送信記録、ロック。Git管理外です。 |
| 収集サマリーと詳細 | `main:summaries/`、`daily-news-data:data/` | Webは収集サマリーと、ローカルに取得したデータブランチを読みます。 |
| Webの設定 | `config/settings.json`、ブラウザー | 収集・掲載・音声の設定はCLIと共有します。テーマはブラウザーに保存します。 |

同一ワークツリーでの生成はファイルロックで直列化します。日次データは処理済み識別子を記録し、原稿保存前に中断した場合は保存済みMarkdownから再開します。Webの編集は保存時に元の内容のSHA-256を照合し、一時ファイルから置換します。文章の末尾にある掲載履歴と収集データの識別子は保存時に保持します。CLIとWebの生成時には新しいファイルだけを書き込みます。

送信は専用Gitインデックスで指定されたMarkdownだけをコミットします。送信時にリモートの版を確認し、同名ファイルの競合や送信ブランチの同時更新を検出します。夜間ワークフローは送信コミットの変更パス、ファイル種別、UTF-8、サイズ、収集データの重複を検証し、マージ後の差分も再検証します。[GitHub Actionsの運用](automation.md#夜間マージを使う)

## ローカルAPI

Goの `web` コマンドが `127.0.0.1` で静的ファイルとJSON APIを提供します。起動時のURLに含まれる一時トークンを `Authorization: Bearer …` で送ります。ブラウザーはトークンをフラグメントから読み、同じタブのセッションストレージに保存します。APIではHostを照合し、更新系のリクエストは同一オリジンと `application/json` に限定します。Markdownプレビューは生のHTMLを無効にし、リンクはHTTP(S)に制限します。

| メソッドとパス | 用途 |
| --- | --- |
| `GET /api/reports` | 保存済みレポートのファイル名一覧 |
| `GET /api/reports/{name}` | 編集用Markdownと更新情報 `revision` |
| `PUT /api/reports/{name}` | `markdown` と `revision` で競合を確認して保存 |
| `POST /api/reports/{name}/publish` | `revision` を確認して保存済み本文を送信 |
| `POST /api/generate` | `day`（JSTの収集日）を指定して生成 |
| `POST /api/reports/{name}/read`、`POST /api/stop` | 選択レポートの読み上げ開始、ワークツリーの再生停止 |
| `GET /api/collections`、`GET /api/collections/{day}` | 収集日一覧、取得状況と候補記事 |
| `POST /api/collections/refresh` | 収集ブランチを取得 |
| `GET /api/settings`、`PUT /api/settings` | 共通設定の取得と `revision` を使った更新 |

## ディレクトリ構成

| パス | 役割 |
| --- | --- |
| `cmd/tech-news/`、`internal/news/` | CLIの入口と、CLI・Web API共通のGo実装 |
| `web/src/`、`web/dist/` | TypeScript・HTML・CSSのソースとビルド出力 |
| `design/design.html` | 画面構成とUIデザインの参照 |
| `.agents/skills/` | 生成・閲覧・読み上げ・停止のCodexスキル |
| `.github/workflows/`、`scripts/merge-reports.sh` | 定期収集と夜間マージ |
| `config/` | 収集、掲載、音声、Codex入力・出力の設定 |
| `tech_news/`、`tests/` | 移行前のPython実装と互換性確認用テスト |

## テスト

```sh
go test ./...
go vet ./...
go test -race ./...
python3 -m unittest discover -s tests
npm --prefix web ci
npm --prefix web run build
```

`internal/news/testdata/python-parity.json` はPython実装で生成した比較用データです。Goのテストで収集結果、日次JSONの識別子、Markdown、読み上げ原稿を固定入力で照合します。

[READMEに戻る](../README.md)
