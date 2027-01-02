# Python移行の棚卸し

移行前の参照点は `d8d1814`。GoとPythonの両方を残した状態で比較する。現在の `python3 -m tech_news` はGoバイナリの互換ランチャーで、下表のPythonモジュールは比較用の旧実装である。

| 工程 | 現行Goの担当 | 既存Pythonと移行時の確認点 |
| --- | --- | --- |
| 2 CLI | `cli.go` | `__main__.py` はGoを起動する。全コマンドの引数、終了コード、作業ルートと実行ブランチの制限を確認する。 |
| 3 収集・生成 | `collect.go`、`snapshot.go`、`batch.go`、`report.go` | `collect.py`、`snapshots.py`、`batch.py`、`report.py` がある。日付指定、既存の日次JSON、Codexの確認結果、掲載履歴、処理済み状態を照合する。 |
| 4 保存・Git | `report_store.go`、`report_operations.go`、`report_git.go` | `report.py` にMarkdown生成、`snapshots.py` に収集データのGit読み取りがある。保留リスト、自動コミット、pushと再試行、同期、マージ検証を確認する。 |
| 5 読み上げ | `speech.go` | `speech.py` と `playback.py` がある。原稿選択、音声保存、同じワークツリーでの再生停止を確認する。 |
| 6 Web | `editor.go`、`editor_actions.go` | PythonのWeb実装はない。TypeScriptが使うJSON API、ループバックの待ち受け、トークン、オリジン、リビジョン照合を移植する。 |
| 7 比較 | `internal/news/testdata/python-parity.json` とGoテスト | `tests/python_cli_fixture.py` とPythonテストを起点にし、移行後の通常の入口で比較する。 |

## 実行経路

- Codexスキルは `./.work/bin/tech-news` で収集、保存、閲覧、読み上げ、停止を実行する。
- GitHub Actionsの `collect-news.yml` はGoをビルドし、収集と `scripts/save-collected-news.sh` による日次データ保存に使う。
- `merge-reports.yml` はGoをビルドし、`scripts/merge-reports.sh` からレポート差分を検証する。
- DockerfileはGoバイナリをイメージへコピーし、`docker/daily_reports.py` から日次生成を行う。
- Webフロントエンドは `web/src/` にあり、ビルド出力を現行のGoサーバーが配信する。
