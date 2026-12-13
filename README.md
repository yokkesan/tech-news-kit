# tech-news-kit

IT技術・AI・セキュリティの公開ニュースを定期収集し、一次情報に基づく日本語レポートを作成するツールです。GitHub Actionsが候補を収集し、ローカルのMacでCodex CLIが一次情報を確認します。レポートと読み上げ原稿を保存し、必要なときに再生できます。

## 主な機能

- **定期収集** — 18の情報源から候補を取得し、公開URL・日時・識別子などのメタデータと取得状況をJSTの日付別に保存します。
- **定期生成** — 日次JSONの対象期間を引き継ぎ、確認済みの記事を重要度で絞り込みます。出典URLやCVE・GHSAなどの識別子で重複をまとめ、過去のレポートの掲載履歴も参照します。
- **レポート閲覧** — 保存済みのMarkdownを最新・生成日・ファイル名で選んで表示します。
- **任意読み上げ** — 保存済みの原稿やレポートをmacOSでバックグラウンド再生し、再生中もCodexを操作できます。再生の停止、原稿表示、AIFF保存にも対応します。
- **手動収集・生成** — 任意の期間でニュースを調べたいときに、CodexスキルやCLIを利用できます。

## システム構成・処理フロー

```mermaid
flowchart TD
    Sources["公開情報源（API・フィード・一覧ページ）"]
    subgraph GitHub["GitHub"]
        Collect["Actions — collect-batch で候補を収集"]
        Handoff["日次JSONをアーティファクトで受け渡し"]
        Save["Actions — save-batch で検証・保存"]
        Data["daily-news-data ブランチ — data/YYYY-MM-DD.json"]
        Summary["main ブランチ — summaries/YYYY-MM-DD.json"]
        Collect --> Handoff --> Save --> Data
        Save --> Summary
    end
    subgraph Mac["ローカルのMac"]
        Schedule["LaunchAgent が定期起動"]
        Generate["generate-batch が日次JSONを取得・検証"]
        Verify["Codex CLI が公開ページで一次情報を確認"]
        Report["reports/ に Markdown を保存"]
        Script["narration/ に読み上げ原稿を保存"]
        Read["任意 — read または tech-news-read"]
        Output["バックグラウンド再生"]
        Export["原稿表示・AIFF保存"]
        Stop["任意 — stop または tech-news-stop で再生を停止"]
        View["任意 — view または tech-news-view でレポート表示"]
        Schedule --> Generate --> Verify --> Report --> Script
        Report --> Read
        Report --> View
        Script --> Read --> Output
        Read --> Export
        Stop --> Output
    end
    Sources --> Collect
    Data -->|"Git fetch"| Generate
```

同日中に再収集した場合、一部の情報源が失敗しても正常に取得した候補を保存し、失敗した情報源の既存候補は対象期間内かつ設定上限まで保持します。全情報源が失敗した場合は同日分の保存済みデータを保持した上で失敗状況を記録し、Actions の実行結果を失敗にします。

日次サマリーには収集日時（JST）、保存候補の合計、情報源ごとの取得件数・保存件数・ステータス・理由コードを記録します。`received` は公開データへの変換前の候補件数、`saved` は既存データとの統合後の件数です。候補や取得結果が変わったときに日次データとサマリーを一括で push します。同日中の再収集で時刻だけが変わった場合はファイルを更新せず、各情報源の取得状況は Actions のログに出力します。

## ディレクトリ構成

```text
.agents/skills/
├── tech-news-report/          手動収集とレポート生成
├── tech-news-read/            バックグラウンド再生・原稿表示・音声保存
├── tech-news-stop/            このワークスペースの読み上げを停止
└── tech-news-view/            保存済みレポートの閲覧
.github/workflows/
└── collect-news.yml           GitHub Actionsの収集・保存
config/
├── settings.json              収集・掲載・音声・自動実行の設定
├── sources.json               情報源と取得・保存条件
└── verified-schema.json       定期生成で使うCodex出力スキーマ
tech_news/                     Python CLIと各処理の実装
summaries/                     日次収集サマリー（main）
tests/                         単体・回帰テスト
```

ローカル実行時に `.work/`（作業用JSON、バッチの状態、ログ）、`reports/`（Markdown）、`narration/`（テキスト）、`audio/`（AIFF）が必要に応じて作成されます。これらはGitの追跡対象外です。日次収集データはデータ用ブランチの `data/` に蓄積します。

## 動作環境・前提条件

| 用途 | 必要なもの |
| --- | --- |
| Python CLI | Python 3.10以降、`Asia/Tokyo` を参照できるタイムゾーンデータ。Pythonの外部パッケージは不要です。 |
| 定期収集 | GitHub Actionsを有効にしたリポジトリと、同じリポジトリ内のデータ用ブランチ。ワークフローは `ubuntu-latest` で動作します。 |
| 定期生成 | macOS、Git、Web検索と非対話実行が使えるCodex CLI、ChatGPTログイン。Gitリモートには非対話で接続できる必要があります。 |
| Codexスキル | リポジトリをローカルで開いたCodex。手動レポートの作成には公開ページの閲覧機能が必要です。 |
| 再生・AIFF保存 | macOSとインストール済みの日本語音声。原稿表示はPython CLIだけで利用できます。 |

## 情報収集先一覧

[sources.json](config/sources.json) に定義された18件は、既定ですべて有効です。`ID` は手動収集時の `--source` に指定できます。

| 分類 | 情報源 | ID | 取得方式 |
| --- | --- | --- | --- |
| コミュニティ・技術メディア・ニュースレター | Hacker News | `hacker-news` | API |
| | GitHub Trending | `github-trending` | HTML |
| | InfoQ | `infoq` | フィード |
| | Lobsters | `lobsters` | フィード |
| | TLDR | `tldr` | HTML |
| | Product Hunt | `product-hunt` | HTML |
| 脆弱性データベース・機関・メディア | CISA KEV | `cisa-kev` | JSONカタログ |
| | NVD | `nvd` | API |
| | GitHub Advisory Database | `github-advisory` | API |
| | JVN | `jvn` | フィード |
| | IPA | `ipa` | HTML |
| | The Hacker News | `the-hacker-news` | フィード |
| 企業の公式ブログ・更新情報 | GitHub Changelog | `github-changelog` | フィード |
| | Google Cloud Blog | `google-cloud` | HTML |
| | AWS What's New | `aws-whats-new` | フィード |
| | OpenAI News | `openai-news` | HTML |
| | Anthropic News | `anthropic-news` | HTML |
| | Cloudflare Blog | `cloudflare-blog` | フィード |

## 導入・セットアップ

### 1. GitHub Actionsで定期収集を有効にする

1. リポジトリの既定ブランチ `main` に [collect-news.yml](.github/workflows/collect-news.yml) があることを確認します。収集は毎日 **04:00 JST** にスケジュールされています。変更する場合は `timezone: Asia/Tokyo` を基準に `on.schedule` の `cron` を編集します。[GitHub Actionsのスケジュール仕様](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule)
2. 最新の `main` を起点に、同じリポジトリに `daily-news-data` を作成します。
3. **Settings → Actions → General** でワークフローと使用するアクション（`checkout`、`upload-artifact`、`download-artifact`）を許可します。保存ジョブの `GITHUB_TOKEN` には `main` と `daily-news-data` の両方への push が必要です。ブランチ保護・ルールセットが push を拒否した場合は、どちらのブランチにも保存せず実行が失敗します。
4. **Settings → Secrets and variables → Actions → Variables** で `TECH_NEWS_COMMIT_EMAIL` に集計対象の GitHub アカウントに紐づくメールアドレスを設定します。アドレスは Git のコミット情報に入るため、GitHub の `noreply` アドレスが利用できます。サマリーはそのアドレスを著者に、GitHub Actions Bot をコミッターに設定し、件名に `[automated]` を付けます。グラフへの反映には、フォーク元から独立したリポジトリの既定ブランチへのコミットや、アカウントとリポジトリの関係など、GitHub の集計条件が適用されます。[GitHub のコントリビューション集計条件](https://docs.github.com/en/account-and-profile/reference/profile-contributions-reference#contribution-criteria-for-commits)
5. 同じ画面で `TECH_NEWS_ENABLED` を `true` に設定します。**Actions → Collect tech news → Run workflow** から `main` を選び、`daily-news-data` の `data/YYYY-MM-DD.json` と `main` の `summaries/YYYY-MM-DD.json` を確認します。収集を停止するには `TECH_NEWS_ENABLED` を削除するか `false` に変更します。

### 2. ローカルで生成を確認する

セットアップしたリポジトリをクローンし、以降のコマンドはそのルートで実行します。

```sh
git clone https://github.com/YOUR-GITHUB-USER/tech-news-kit.git
cd tech-news-kit
python3 --version
codex login status
git ls-remote --exit-code origin refs/heads/daily-news-data
```

`YOUR-GITHUB-USER` を自分のGitHubユーザー名に置き換えます。Gitのリモート・ブランチ名をカスタマイズした場合は `ls-remote` の引数も合わせます。Codexのログイン状態が `Logged in using ChatGPT` になるよう、必要に応じて `codex login` でChatGPTにログインします。[Codexの認証](https://learn.chatgpt.com/docs/auth?surface=cli)

```sh
python3 -m tech_news generate-batch
python3 -m tech_news read --latest-narration --script-only
```

生成に成功すると、同じ日時のレポート `reports/YYYY-MM-DD_HHmmss.md` と読み上げ原稿 `narration/YYYY-MM-DD_HHmmss.txt` が作成されます。

### 3. Macで定期生成を登録する

日本時間 **05:00** から生成します。LaunchAgentは登録したユーザーのログインセッションで、Macのローカル時刻を基準に動作します。以下の設定はMacのタイムゾーンが日本時間の場合の指定です。[Appleの定期ジョブ仕様](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/ScheduledJobs.html)

```sh
mkdir -p "$HOME/Library/LaunchAgents"
agent="$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
python3 -m tech_news launch-agent --hour 5 --minute 0 > "$agent" &&
  plutil -lint "$agent" &&
  launchctl bootstrap "gui/$(id -u)" "$agent"
```

ログは `.work/news-batch.out.log` と `.work/news-batch.err.log` に出力されます。停止や設定変更の前には、次のコマンドで登録を解除します。

```sh
launchctl bootout "gui/$(id -u)" "$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
```

## 利用方法

### 定期生成と読み上げ

生成は未処理の日次データを古い日付から処理します。既定では1回につき最大2件を処理し、古いデータも対象に含めます。定期起動は既定で30分間隔でも実行され、開始時刻や再試行時刻を確認します。認証エラー（終了コード10）の再試行待ちは既定60分、利用上限（終了コード11）は既定360分です。必要なときは `python3 -m tech_news generate-batch` で待機時間を経ずに実行できます。

レポートには対象期間、記事の重要度、公開日時、一次出典を記載します。日付しか確認できなかった記事でも、閲覧した一次出典のURLが対象の公式フィードに掲載された記事URLと一致し、フィードの公開時刻が原典の日付と整合する場合は、その時刻を補います。時刻を確認できない場合は原典の日付を表示し、対象期間の境界に当たる記事にはその旨を添えます。

定期生成は原稿の保存まで行います。音声を聞くときは `read` を実行します。対象を省略すると、最新のレポートと原稿をファイル名の日時で比較して選びます。対象を指定する場合は、実際のレポートまたは原稿のパスを渡します。利用可能な日本語音声は `say -v '?'` で確認できます。

`read` は音声をバックグラウンドで生成・再生します。読み上げの開始が表示されたら、再生中でもCodexで次の操作ができます。同じワークスペースで同時に再生できるニュースは1件です。途中で止めるには、再生を始めたワークスペースで `$tech-news-stop` または `stop` コマンドを実行します。停止後は別の原稿を再生できます。開始の表示後に音声が出ない場合は `.work/playback/error.log` を確認してください。

```sh
python3 -m tech_news read
python3 -m tech_news stop
python3 -m tech_news read --latest-narration --script-only
python3 -m tech_news read --latest-narration --save-audio
```

### Codexスキル

Codex CLIやIDE拡張でリポジトリのルートを作業フォルダにすると、同梱の `.agents/skills/` が読み込まれます。スキルは `$` から選択するか、次のように名前を明示して呼び出します。[Codexのスキル配置と呼び出し](https://learn.chatgpt.com/docs/build-skills)

| Codexへの入力例 | 動作 |
| --- | --- |
| `$tech-news-view` | 最新の保存済みレポートを表示 |
| `$tech-news-view 2026-12-12` | 指定した生成日（JST）の最新レポートを表示 |
| `$tech-news-view 2026-12-12_081500.md` | 指定したファイルのレポートを表示 |
| `$tech-news-read 最新ニュースを読み上げてください` | 最新のレポートまたは原稿をバックグラウンドで再生 |
| `$tech-news-stop` | 同じワークスペースで再生中のニュースを停止 |
| `$tech-news-read 最新の生成済み原稿を表示してください` | 原稿だけを対象に最新のものを表示 |
| `$tech-news-read 最新ニュースを音声ファイルに保存してください` | `audio/` にAIFFを保存 |
| `$tech-news-report 直近48時間のニュースをまとめてください` | 候補を手動収集し、一次情報を確認して `reports/` に保存 |

`tech-news-view` は、開いているワークスペースの `reports/` にあるMarkdownをそのまま表示します。該当するレポートがなければその旨を表示します。同じ選択方法はCLIでも利用できます。

```sh
python3 -m tech_news view
python3 -m tech_news view 2026-12-12
python3 -m tech_news view reports/2026-12-12_081500.md
```

### 手動収集・レポート保存

取得状況を調べたり、対象期間や収集先を指定したりする場合は `collect` を実行します。収集結果は `.work/collect-*.json` に保存されます。自分で一次情報を確認した場合は、[入力仕様](.agents/skills/tech-news-report/references/verified-input.md) に沿った確認済みJSONを `.work/` に作成し、`report` に両方のファイル名を渡します。

```sh
python3 -m tech_news collect --hours 48 --source cisa-kev --source github-changelog
python3 -m tech_news report --collection collect-REPLACE.json --verified verified-REPLACE.json
```

`collect-REPLACE.json` と `verified-REPLACE.json` は、実際のファイル名に置き換えてください。

## 設定ファイル

| ファイル | 主な設定 |
| --- | --- |
| [config/settings.json](config/settings.json) | 対象期間 `lookback_hours`（24時間）、掲載上限 `max_stories`（12件）、最低重要度 `minimum_importance`（`medium` または `high`、既定は `medium`）、除外ドメイン、通信サイズ・時間・並列数の上限、音声名と話速（`Kyoko`・180）。`timezone` は `Asia/Tokyo` 固定。 |
| [config/sources.json](config/sources.json) | `enabled` と `limit` で情報源の有効化と候補数を設定。`allowed_hosts` は取得先、`archive_hosts`・`archive_path` は日次JSONに保存できるURLを制限します。`publisher_timestamps` はフィードの公開時刻を利用する設定で、既定では GitHub Changelog に指定されています。 |
| [config/verified-schema.json](config/verified-schema.json) | 定期生成が `codex exec` の出力に要求するJSONスキーマ。 |

`settings.json` の `automation` でGitの参照先（既定は `origin` の `daily-news-data`）、処理対象データの最大経過時間（`max_data_age_hours`、既定の `null` は上限なし）、1回の処理件数、再試行間隔、候補数、GitとCodexのタイムアウトを設定します。`codex_auth_store` は既存のログインに合わせて `file`、`keyring`、`auto` を指定できます。既定の `null` はCodexの既定値を使います。`delay_retry_minutes` を変更した場合は、LaunchAgentを再生成して登録し直します。

## セキュリティ

- **収集先の制限** — 直接取得とリダイレクトは、情報源ごとの許可ホスト、公開IPアドレス、HTTPSに限定します。ZennとQiitaは候補・出典から除外します。
- **権限と保存範囲** — 収集ジョブは `contents: read`、保存ジョブは `contents: write` で動作します。保存ジョブは受け渡しデータの形式と公開URLを再検証します。日次JSONに含めるのは公開メタデータと取得状況に限り、記事本文・見出し・生のエラー出力は除きます。Codexの認証はローカルに置きます。
- **外部コンテンツの扱い** — 定期生成では、日次JSONをブランチのチェックアウトなしで読み取ります。外部ページは未信頼データとして扱い、Codexは読み取り専用・一時セッションで実行します。シェルなどの機能を無効化し、一次出典や続報の根拠URLをWeb閲覧イベントと照合します。レポートを利用する際は、記述や対策をリンク先の一次情報で確認してください。

## テスト

リポジトリのルートから実行します。テストは外部通信と実際の音声再生を必要としません。

```sh
python3 -m unittest discover -s tests -v
python3 -m compileall -q tech_news tests
```

実環境での確認には、GitHub Actionsの初回実行とMacでの `generate-batch`、`read --latest-narration --script-only` を使います。
