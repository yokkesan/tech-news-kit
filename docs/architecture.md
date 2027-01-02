# システム設計

## 処理フロー

```mermaid
flowchart LR
    Sources["公開情報源"] --> Collector["GitHub Actionsで収集"]
    Collector --> Data["report-submissions の日次JSON"]
    Collector --> Summary["main の収集サマリー"]
    Data --> Generate["Pythonで日次データを検証しCodexで一次情報を確認"]
    CLI["Python CLIとCodexスキル"] --> Generate
    Web["ローカルWebエディター"] --> Generate
    Generate --> Reports["共有の reports/"]
    Reports --> Playback["Pythonで読み上げ・停止"]
    Web --> Reports
    CLI --> Reports
    Reports -->|保存時にコミットとpush| Execution["実行専用ブランチ report-submissions"]
    MainCode["main の最新コード"] -->|sync| Execution
    Execution -->|夜間に reports の差分をマージ| Main["main の reports/"]
    Summary --> Web
    Data --> Web
```

`generate-batch` とWebの生成は同じPython関数を呼び、日次JSONの対象期間と識別子を引き継ぎます。Codexスキルによる手動生成は、`collect` の結果と一次情報を確認したJSONを `report` に渡します。どちらも同じ重要度・掲載履歴・重複判定を使います。[入力と掲載の基準](../.agents/skills/tech-news-report/references/verified-input.md)

## 実行ブランチ

CLIのユーザー向けコマンドとWebの起動は、Gitの現在のブランチが `report-submissions` であることと、作業ディレクトリがルートであることを確認します。Web APIもリクエストごとにブランチを確認します。CodexスキルもPython CLIを呼びます。収集用の `collect-batch`、`save-batch`、`data-branch` とマージ検証用の `validate-report-merge` はGitHub Actionsで実行できるように分けています。

## 保存と競合

| データ | 保存先 | 扱い |
| --- | --- | --- |
| レポート | `reports/YYYY-MM-DD_HHmmss[_NNN].md` | JSTの生成日時と同秒時の連番。実行専用ブランチで生成・編集し、保存時に自動コミットします。 |
| 読み上げ原稿・音声 | `narration/`、`audio/` | ローカルのみ。 `read` はレポートを指定すれば現在のMarkdownを使用します。 |
| 作業データ | `.work/` | 入力JSON、処理済み識別子、未コミットのレポート名、ロック。Git管理外です。 |
| 収集サマリーと詳細 | `main:summaries/`、`report-submissions:data/` | Webは収集サマリーと、リモートから取得した実行専用ブランチを読みます。 |
| Webの設定 | `config/settings.json`、ブラウザー | 収集・掲載・音声の設定はCLIと共有します。テーマはブラウザーに保存します。 |

同一ワークツリーでの生成はファイルロックで直列化します。日次データは処理済み識別子を記録し、原稿保存前に中断した場合は保存済みMarkdownから再開します。Webの編集は保存時に元の内容のSHA-256を照合し、一時ファイルから置換します。文章の末尾にある掲載履歴と収集データの識別子は保存時に保持します。CLIとWebの生成時には新しいファイルだけを書き込みます。

レポートの自動コミットは、今回の操作で保存したMarkdownのパスだけを指定します。設定ファイルや他のステージ済み変更は取り込みません。ローカルコミットに失敗した場合は対象レポート名を `.work/pending-reports.json` に残します。pushはfast-forwardの更新だけを許可します。同時に日次収集だけが更新され、ローカルのコミットに収集データの変更がない場合は、更新を取り込んでpushを再試行します。別ユーザーのレポート更新などで拒否された場合はローカルコミットを保持します。`sync` は未コミットのレポートを確定してからリモートの実行ブランチと `main` を取り込みます。

夜間ワークフローは前回反映時の実行ブランチのコミットを記録し、前回以降の `reports/` の差分を三方向で適用します。実行ブランチが前回反映後の `main` を同期済みの場合は、新しい共通コミットを差分の起点にします。適用前後にパス、ファイル種別、UTF-8、サイズ、重複を検証します。`main` にはレポートの差分を含む単独のコミットを作るため、実行専用ブランチの収集データ、ソース、設定は入りません。[GitHub Actionsの運用](automation.md#夜間マージを使う)

## ローカルAPI

Pythonの `web` コマンドが `127.0.0.1` で静的ファイルとJSON APIを提供します。起動時のURLに含まれる一時トークンを `Authorization: Bearer …` で送ります。ブラウザーはトークンをフラグメントから読み、同じタブのセッションストレージに保存します。APIではHostを照合し、更新系のリクエストは同一オリジンと `application/json` に限定します。Markdownプレビューは生のHTMLを無効にし、リンクはHTTP(S)に制限します。

| メソッドとパス | 用途 |
| --- | --- |
| `GET /api/reports` | 保存済みレポートのファイル名一覧 |
| `GET /api/reports/{name}` | 編集用Markdownと更新情報 `revision` |
| `PUT /api/reports/{name}` | `markdown` と `revision` で競合を確認して保存・自動push |
| `POST /api/generate` | `day`（JSTの収集日）を指定して生成 |
| `POST /api/reports/{name}/read`、`POST /api/stop` | 選択レポートの読み上げ開始、ワークツリーの再生停止 |
| `GET /api/collections`、`GET /api/collections/{day}` | 収集日一覧、取得状況と候補記事 |
| `POST /api/collections/refresh` | 収集ブランチを取得 |
| `GET /api/settings`、`PUT /api/settings` | 共通設定の取得と `revision` を使った更新 |

## ディレクトリ構成

| パス | 役割 |
| --- | --- |
| `cmd/tech-news/`、`internal/news/` | 比較用に保持しているGo実装 |
| `web/src/`、`web/dist/` | TypeScript・HTML・CSSのソースとビルド出力 |
| `design/design.html` | 画面構成とUIデザインの参照 |
| `.agents/skills/` | 生成・閲覧・読み上げ・停止のCodexスキル |
| `.github/workflows/`、`scripts/save-collected-news.sh`、`scripts/merge-reports.sh` | 定期収集と夜間マージ |
| `config/` | 収集、掲載、音声、Codex入力・出力の設定 |
| `tech_news/`、`tests/` | CLI・Web API共通のPython実装とテスト |

## テスト

```sh
go test ./...
go vet ./...
go test -race ./...
python3 -m unittest discover -s tests
npm --prefix web ci
npm --prefix web run build
```

`internal/news/testdata/python-parity.json` はPython実装で生成した比較用データです。Go・Python双方のテストで収集結果、日次JSONの識別子、Markdown、読み上げ原稿を固定入力で照合します。

[READMEに戻る](../README.md)
