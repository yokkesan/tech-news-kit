# tech-news-kit

IT技術・AI・セキュリティの公開ニュースを集め、一次情報に基づく日本語レポートを作成します。

## 主な機能

- 関連する情報源からニュース候補を手動・定期収集
- 一次情報を確認し、重要度で絞り込んだMarkdownレポートを作成
- 保存済みレポートの閲覧、日本語読み上げ、AIFF保存
- ローカルWebエディターでの生成・Markdown編集と、保存済みレポートの夜間マージ

## 動作環境

- ビルドにはGo 1.27.5。実行時はビルド済みの `tech-news` バイナリを使います。
- Codex CLIまたはIDE拡張（レポート作成にはWeb閲覧機能が必要）
- 音声の再生・保存にはmacOS 13以降と日本語音声

## セットアップ

```sh
git clone https://github.com/yokkesan/tech-news-kit.git
cd tech-news-kit
git switch --track origin/report-submissions
go build -o .work/bin/tech-news ./cmd/tech-news
```

CLI・Codexスキル・Webエディターは実行専用ブランチ `report-submissions` のルートで使います。初回セットアップでリモートにこのブランチがまだない場合は、上の `git switch` の代わりに `git switch -c report-submissions origin/main` を実行してください。ビルド後に `./.work/bin/tech-news sync` を実行するとリモートに作成されます。

実行専用ブランチには、GitHub Actionsが収集した日次JSONを `data/` に保存します。CLIとWebはこのデータを読み込み、生成・編集したMarkdownを `reports/` に自動コミット・pushします。Gitの著者情報、リモート認証、実行専用ブランチへの書き込み権限が必要です。[同期と失敗時の再試行](docs/usage.md#実行専用ブランチを同期する)

## 使い方

| Codexスキル | 用途 |
| --- | --- |
| `$tech-news-report` | ニュースを収集し、レポートを作成 |
| `$tech-news-view` | 最新または指定したレポートを表示 |
| `$tech-news-read` | 読み上げ、原稿表示、AIFF保存 |
| `$tech-news-stop` | 同じワークスペースで再生中の読み上げを停止 |

## Webエディターを使う場合

Node.js 20以降とnpmでWebエディターをビルドし、リポジトリのルートから起動します。

```sh
npm --prefix web ci
npm --prefix web run build
./.work/bin/tech-news web
```

ターミナルに表示されたURLをブラウザーで開きます。起動URLにはローカル操作用の一時トークンが含まれます。[Webエディターの使い方](docs/usage.md#webエディターで生成編集する)

## 詳細ドキュメント

- [使い方とCLI](docs/usage.md)
- [自動実行](docs/automation.md)
- [システム設計](docs/architecture.md)
- [設定と情報収集先](docs/configuration.md)
