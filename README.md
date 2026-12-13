# tech-news-kit

IT技術・AI・セキュリティの公開ニュースを収集し、一次情報に基づく日本語レポートを作成するツールです。定期運用では GitHub Actions が候補を収集し、ローカルの Mac で Codex CLI が一次情報を確認します。

## 主な機能

- 18の情報源からニュース候補を取得し、公開URLや日時、取得状況をJSTの日付ごとに保存します。
- 一次情報を確認した記事を重要度で絞り込み、同じ話題や過去に掲載した記事の重複を整理して、Markdownと読み上げ原稿を生成します。
- 保存済みのレポートを最新・生成日・ファイル名で選んで表示します。
- Macで原稿やレポートをバックグラウンド再生し、停止、原稿表示、AIFF保存ができます。
- CodexスキルやPython CLIで、必要な期間の候補を手動収集してレポートを作成できます。

## 動作環境

| 用途 | 必要なもの |
| --- | --- |
| Python CLI | Python 3.10以降、`Asia/Tokyo` を参照できるタイムゾーンデータ。Pythonの外部パッケージは不要です。 |
| 定期収集 | GitHub Actionsを有効にしたリポジトリと、同じリポジトリ内のデータ用ブランチ。ジョブは `ubuntu-latest` で実行されます。 |
| 定期生成 | macOS、Git、Web検索と非対話実行が使えるCodex CLI、ChatGPTログイン、Gitリモートへの非対話接続。 |
| Codexスキル | このリポジトリを開いたCodex CLIまたはIDE拡張。レポートの作成にはWeb閲覧機能が必要です。 |
| 再生・AIFF保存 | macOSとインストール済みの日本語音声。原稿表示はPython CLIだけで利用できます。 |

## セットアップ

`YOUR-GITHUB-USER` を自分のGitHubユーザー名に置き換えてクローンします。以降のコマンドはリポジトリのルートで実行します。

```sh
git clone https://github.com/YOUR-GITHUB-USER/tech-news-kit.git
cd tech-news-kit
python3 --version
python3 -m tech_news --help
```

手動で使う場合は、この状態で下記の [使い方](#使い方) に進めます。

定期運用する場合は、[自動実行の手順](docs/automation.md)に沿って GitHub Actions で初回の収集を行い、[Macでログインと接続を確認](docs/automation.md#macで手動生成を確認する)してから、次のコマンドで生成を確認します。

```sh
python3 -m tech_news generate-batch
python3 -m tech_news read --latest-narration --script-only
```

生成に成功すると、同じ日時のレポート `reports/YYYY-MM-DD_HHmmss.md` と読み上げ原稿 `narration/YYYY-MM-DD_HHmmss.txt` が作成されます。確認後、[Macで定期生成を登録](docs/automation.md#macで定期生成を登録する)できます。

## 使い方

### 手動で収集・レポート作成

Codexでリポジトリのルートを開き、`$tech-news-report 直近48時間のニュースをまとめてください` と入力します。Codexが候補を収集し、一次情報を確認してレポートを `reports/` に保存します。

CLIで対象期間や情報源を指定して候補を集めることもできます。

```sh
python3 -m tech_news collect --hours 48 --source cisa-kev --source github-changelog
```

収集結果は `.work/collect-*.json` に保存されます。自分で一次情報を確認した場合は、[入力仕様](.agents/skills/tech-news-report/references/verified-input.md)に沿ったJSONを `.work/` に作成し、収集結果と確認済みJSONのファイル名を渡します。

```sh
python3 -m tech_news report --collection collect-REPLACE.json --verified verified-REPLACE.json
```

`collect-REPLACE.json` と `verified-REPLACE.json` は実際のファイル名に置き換えてください。

### 保存済みレポートを表示・読み上げ

| 操作 | Python CLI |
| --- | --- |
| 最新のレポートを表示 | `python3 -m tech_news view` |
| 指定した生成日（JST）の最新レポートを表示 | `python3 -m tech_news view 2026-12-12` |
| 指定ファイルを表示 | `python3 -m tech_news view reports/2026-12-12_081500.md` |
| 最新のレポートまたは原稿を再生 | `python3 -m tech_news read` |
| 同じワークスペースで再生中のニュースを停止 | `python3 -m tech_news stop` |
| 最新の生成済み原稿を表示 | `python3 -m tech_news read --latest-narration --script-only` |
| 最新の生成済み原稿をAIFFで保存 | `python3 -m tech_news read --latest-narration --save-audio` |

Codexでは `$tech-news-view` に生成日やファイル名を渡せます。音声は `$tech-news-read 最新ニュースを読み上げてください`、`$tech-news-read 最新の生成済み原稿を表示してください`、`$tech-news-read 最新ニュースを音声ファイルに保存してください` のように依頼できます。停止は `$tech-news-stop` を使います。スキルは名前を入力するか、`$` のメニューから選べます。[Codexのスキル配置と呼び出し](https://learn.chatgpt.com/docs/build-skills)

### 詳細ドキュメント

- [システム設計](docs/architecture.md) — 処理フロー、保存先、セキュリティ、テスト
- [自動実行](docs/automation.md) — GitHub ActionsとLaunchAgentの設定、再試行、ログ
- [設定と情報収集先](docs/configuration.md) — 設定ファイル、既定値、情報源のID一覧
