# 使い方とPython CLI

リポジトリのルートで操作します。Python 3.10以降と `Asia/Tokyo` のタイムゾーンデータが必要です。Pythonの外部パッケージは不要です。バージョンとコマンド一覧は次の手順で確認できます。

```sh
python3 --version
python3 -m tech_news --help
```

## Codexスキル

リポジトリをCodex CLIまたはIDE拡張で開くと、同梱の `.agents/skills/` が読み込まれます。スキルは名前を入力するか、`$` のメニューから選べます。[Codexのスキル配置と呼び出し](https://learn.chatgpt.com/docs/build-skills)

| Codexへの入力例 | 動作 |
| --- | --- |
| `$tech-news-report 直近48時間のニュースをまとめてください` | 候補を手動収集し、一次情報を確認してMarkdownを `reports/` に保存 |
| `$tech-news-view` | 最新の保存済みレポートを表示 |
| `$tech-news-view 2026-12-12` | 指定した生成日（JST）の最新レポートを表示 |
| `$tech-news-view 2026-12-12_081500.md` | 指定ファイルのレポートを表示 |
| `$tech-news-read 最新ニュースを読み上げてください` | 最新のレポートまたは原稿を再生 |
| `$tech-news-read 最新の生成済み原稿を表示してください` | 原稿だけを対象に最新のものを表示 |
| `$tech-news-read 最新ニュースを音声ファイルに保存してください` | AIFFを `audio/` に保存 |
| `$tech-news-stop` | 同じワークスペースで再生中の読み上げを停止 |

## CLIで手動収集・レポート作成

CLIで対象期間や情報源を指定して候補を集めることもできます。

```sh
python3 -m tech_news collect --hours 48 --source cisa-kev --source github-changelog
```

収集結果は `.work/collect-*.json` に保存されます。自分で一次情報を確認した場合は、[入力仕様](../.agents/skills/tech-news-report/references/verified-input.md)に沿ったJSONを `.work/` に作成し、収集結果と確認済みJSONのファイル名を渡します。

```sh
python3 -m tech_news report --collection collect-REPLACE.json --verified verified-REPLACE.json
```

`collect-REPLACE.json` と `verified-REPLACE.json` は実際のファイル名に置き換えてください。

## CLIでレポート表示・読み上げ

再生とAIFF保存にはmacOSとインストール済みの日本語音声が必要です。原稿表示はPython CLIだけで利用できます。

| 操作 | Python CLI |
| --- | --- |
| 最新のレポートを表示 | `python3 -m tech_news view` |
| 指定した生成日（JST）の最新レポートを表示 | `python3 -m tech_news view 2026-12-12` |
| 指定ファイルを表示 | `python3 -m tech_news view reports/2026-12-12_081500.md` |
| 最新のレポートまたは原稿を再生 | `python3 -m tech_news read` |
| 同じワークスペースで再生中のニュースを停止 | `python3 -m tech_news stop` |
| 最新の生成済み原稿を表示 | `python3 -m tech_news read --latest-narration --script-only` |
| 最新の生成済み原稿をAIFFで保存 | `python3 -m tech_news read --latest-narration --save-audio` |

`view` は作業中のワークスペースの `reports/` にあるMarkdownをそのまま表示します。該当ファイルがなければ、その旨を表示します。

定期生成は原稿の保存まで行います。音声を聞くには `read` を実行します。対象を省略すると、保存済みのレポートと原稿をファイル名の日時で比較して選びます。対象を指定する場合は `reports/<レポート名>.md` または `narration/<原稿名>.txt` を渡します。利用可能な日本語音声は `say -v '?'` で確認できます。

`read` は音声をバックグラウンドで生成・再生します。再生を開始したあともCodexで次の操作ができます。同じワークスペースで同時に再生できるニュースは1件です。開始したワークスペースで `stop` または `$tech-news-stop` を実行すると、別の原稿を再生できるようになります。開始メッセージのあとに音声が出ない場合は `.work/playback/error.log` を確認してください。

[READMEに戻る](../README.md)
