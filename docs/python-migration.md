# Python移行の棚卸し

移行前の参照点は `d8d1814`。工程7ではGoとPythonの両方を残した状態で比較した。移行前の `python3 -m tech_news` はGoバイナリの互換ランチャーで、下表のPythonモジュールは比較用の旧実装だった。

| 工程 | 現行Goの担当 | 既存Pythonと移行時の確認点 |
| --- | --- | --- |
| 2 CLI | `cli.go` | `__main__.py` はGoを起動する。全コマンドの引数、終了コード、作業ルートと実行ブランチの制限を確認する。 |
| 3 収集・生成 | `collect.go`、`snapshot.go`、`batch.go`、`report.go` | `collect.py`、`snapshots.py`、`batch.py`、`report.py` がある。日付指定、既存の日次JSON、Codexの確認結果、掲載履歴、処理済み状態を照合する。 |
| 4 保存・Git | `report_store.go`、`report_operations.go`、`report_git.go` | `report.py` にMarkdown生成、`snapshots.py` に収集データのGit読み取りがある。保留リスト、自動コミット、pushと再試行、同期、マージ検証を確認する。 |
| 5 読み上げ | `speech.go` | `speech.py` と `playback.py` がある。原稿選択、音声保存、同じワークツリーでの再生停止を確認する。 |
| 6 Web | `editor.go`、`editor_actions.go` | PythonのWeb実装はない。TypeScriptが使うJSON API、ループバックの待ち受け、トークン、オリジン、リビジョン照合を移植する。 |
| 7 比較 | `internal/news/testdata/python-parity.json` とGoテスト | `tests/python_cli_fixture.py` とPythonテストを起点にし、移行後の通常の入口で比較する。 |

## 移行前の実行経路

- Codexスキルは `./.work/bin/tech-news` で収集、保存、閲覧、読み上げ、停止を実行する。
- GitHub Actionsの `collect-news.yml` はGoをビルドし、収集と `scripts/save-collected-news.sh` による日次データ保存に使う。
- `merge-reports.yml` はGoをビルドし、`scripts/merge-reports.sh` からレポート差分を検証する。
- DockerfileはGoバイナリをイメージへコピーし、`docker/daily_reports.py` から日次生成を行う。
- Webフロントエンドは `web/src/` にあり、ビルド出力を現行のGoサーバーが配信する。

## Python CLIの互換条件

Python版の直接起動は `python3 -m tech_news` とする。運用を切り替える工程8まで既存の入口を使えるようにし、開発中のPython実装は独立したモジュールから検証する。

| コマンド | 引数 |
| --- | --- |
| `collect` | `--hours`、繰り返し指定できる `--source` |
| `report` | 必須の `--collection` と `--verified` |
| `view` | 任意の生成日またはレポート名 |
| `read` | 任意のレポート名または原稿名、`--latest-narration`、`--script-only`、`--save-audio` |
| `stop`、`sync`、`data-branch` | 引数なし |
| `collect-batch` | 必須の `--output-dir` |
| `save-batch` | 必須の `--input-dir` と `--output-dir`、任意の `--summary-dir` |
| `generate-batch` | `--date YYYY-MM-DD`、`--result-json` |
| `web` | `--port`、既定値は8787 |
| `validate-report-merge` | 必須の `--base` と `--tree`、任意の `--reports-only` |

- 収集ワークフローの3コマンドとマージ検証は `main` からも実行できる。利用者向けコマンドはリポジトリルートと `report-submissions` を確認する。
- 成功・生成待ちは終了コード0、処理エラーは1、引数エラーは2、全取得失敗は3、Codexの認証・上限エラーはそれぞれ10・11とする。
- シェルとDockerが読む標準出力を維持する。日次収集と保存はファイル名を返し、`generate-batch --result-json` は `saved` と保存時の `created`、`report` を返す。進捗とエラーは現行コマンドの出力先に合わせる。
- `data/` と `summaries/` の既存JSON、`reports/` のMarkdownと末尾メタデータ、`.work/` の再開情報を読み込めることを検証する。

## 工程9の検証結果

| 確認した経路 | 結果 |
| --- | --- |
| Go・Pythonの互換性 | 同じ固定入力で18情報源の候補、日次JSONと識別子、レポート、読み上げ原稿、重複除外が一致した。手元の `origin/report-submissions` にある日次JSON9件もPythonで読み取れた。 |
| 公開情報源の収集 | 2027年1月2日（JST）の実収集で18情報源中16件が正常、1件が部分取得、1件が取得失敗。計160候補を日次JSONとして出力した。 |
| CLI・Web・Git | 隔離したローカルGitとCodexの固定応答で、日次データ保存、バッチ生成、再実行時の重複防止、閲覧・原稿出力を確認した。ビルド済みWeb画面の配信、API認証、収集詳細、編集の保存・競合検出、設定更新、レポートの `main` 反映も通った。 |
| Docker | イメージのビルド、通信を無効にしたコンテナでのPython CLI起動・設定読み込み、スケジューラーの再試行テストが通った。 |
| 自動テスト | Pythonの既存テストと移行比較テスト66件、Dockerスケジューラー1件、Goの既存テスト、TypeScriptのビルドが通った。 |

GitHub上でのActions起動、実アカウントのCodex応答を使う生成、認証付きDocker定期実行、macOSでの実音声再生、ブラウザー上の操作は未確認。今回の送信とブランチ反映の検証は一時のローカルリポジトリで実施した。

## 工程10の整理

Goのソースと依存定義を削除した。移行時に照合した固定入力と期待値を `tests/fixtures/python-parity.json` に移し、Pythonの回帰テストで使用する。

削除後に Python 66件とDockerスケジューラー1件のテスト、Webビルド、Dockerビルドが通った。GoをPATHに含めず、固定応答を使った隔離環境で日次データの保存、バッチ生成と重複防止、閲覧と原稿出力、Web編集、レポート反映を再確認した。GoがインストールされていないコンテナでもPython CLIが起動した。
