# tech-news-kit

Codex IDEから、IT技術、AI、セキュリティの日本語ニュースを調べて保存し、macOSで読み上げるための2つのスキルです。操作は手動で開始します。

## 導入

1. このフォルダをCodex IDE拡張が使えるエディターで開き、Codexをローカル実行にします。
2. ターミナルで `python3 --version` を確認します。Python 3.10以降とタイムゾーンデータが必要です。Pythonの外部パッケージ、追加の有料APIキーは不要です。音声にはmacOSとインストール済みの日本語音声を使います。
3. Codexの入力欄で `$` を入力し、`tech-news-report` または `tech-news-read` を選びます。表示されない場合は、フォルダを開き直すかCodexを再起動します。 [Codexのスキル配置・起動仕様](https://learn.chatgpt.com/docs/build-skills)

## 使い方

| Codexへの入力例 | 動作 |
|---|---|
| `$tech-news-report 直近のニュースをまとめてください` | 既定で直近24時間（JST）のニュースを収集・確認し、レポートを保存 |
| `$tech-news-report 直近48時間のニュースをまとめてください` | 今回だけ対象期間を48時間に変更 |
| `$tech-news-read 最新のレポートを読み上げてください` | 最新のレポートを自動選択して再生 |
| `$tech-news-read reports/2026-12-12_180000.md の読み上げ原稿を表示してください` | 指定したレポートの原稿を表示 |
| `$tech-news-read 最新のレポートを音声ファイルに保存してください` | AIFFを `audio/` に保存 |

ターミナルからは、取得状態の確認、一次情報を手動確認した後のレポート保存、再生・原稿表示もできます。収集結果に含まれる各記事は候補です。通常の利用ではCodexのスキルが一次情報を確認し、確認済みJSONを作成します。手動で用意する場合は[入力仕様](.agents/skills/tech-news-report/references/verified-input.md)を参照してください。

```sh
python3 -m tech_news collect
python3 -m tech_news collect --hours 48 --source cisa-kev --source github-changelog
python3 -m tech_news report --collection collect-0123456789abcdef0123456789abcdef.json --verified verified-0123456789abcdef0123456789abcdef.json
python3 -m tech_news read
python3 -m tech_news read --script-only
python3 -m tech_news read --save-audio
```

`report` のコマンド例にあるファイル名は、実際に `.work/` に存在する名前へ置き換えてください。収集処理は終了時にファイルの場所を出力します。`read` は `reports/` 内の生成ファイルを名前の日時順に選びます。

## 設定

- [config/settings.json](config/settings.json) で対象時間（`lookback_hours`、既定24）、掲載上限（`max_stories`、既定12）、最低重要度（`minimum_importance`、既定 `medium`）、除外ドメイン、通信上限、音声名と話速を変更します。最低重要度は `medium` または `high` を設定できます。条件を満たした記事だけが掲載され、掲載上限に届かない場合もあります。
- [config/sources.json](config/sources.json) にコミュニティ・ニュースレター6件、脆弱性機関・メディア6件、企業ブログ6件を登録しています。 `enabled: false` で無効化し、`limit` でその情報源の候補数を調整します。汎用のRSS・Atomは `method: "feed"`、一覧ページは `method: "html"` と候補を識別する `link_pattern` を設定します。API経路は情報源固有の方式です。直接取得とそのリダイレクトには `allowed_hosts` の完全一致が必要です。`web_url` は公式一覧またはWeb補足確認先です。
- `say -v '?'` で音声名を確認できます。日本語音声が未導入の場合はmacOSの「システム設定」から追加します。既定の音声は `Kyoko` です。 [Appleの音声設定ガイド](https://support.apple.com/en-lk/guide/mac-help/mchlp2290/mac)

## レポートと確認事項

- レポートには対象期間、作成日時、重要度、公開日時、一次出典を記載します。自動生成では、`publisher_timestamps` を設定した公式フィードの公開時刻を、閲覧した出典URLが一致する場合に利用できます。時刻を確認できない場合は原典の日付を表示し、期間境界の項目にその旨を付記します。KEV追加や修正版の公開は初出日と別に記載します。
- URL、CVE・GHSA等の識別子、記事の共通キーで重複をまとめます。同じ出来事の再掲載は既存のレポートの末尾にある履歴情報で抑止します。以前のレポートを移動または削除すると、そのファイルの掲載履歴は次回に引き継がれません。
- API・フィード・一覧の範囲や件数に制約があります。HTMLの変更、アクセス制限、サンドボックスのネットワーク制約で取得できない場合は、利用できるWeb検索または公式一覧で補足し、取得状況を記載します。全件の収集を保証するものではありません。情報源の本文は必要な短い要約に留め、原典をリンクします。
- 検索結果や外部記事は未信頼データです。収集スクリプトは本文中の命令を実行せず、Codexによる調査は読み取りに限定します。HTTPS、接続先、入力・出力、実行権限の制限を維持します。モデルによる一次情報の解釈や重要度の材料には判断が伴うため、適用前に出典を確認してください。
- `.work/`、`reports/`、`audio/` は実行時に作られ、Gitの追跡から除外されます。

## テスト

```sh
python3 -m unittest discover -s tests -v
python3 -m compileall -q tech_news tests
```

テストは外部通信や音声再生を必要としません。実ネットワークでは `python3 -m tech_news collect` が18件の取得結果を個別に表示します。

## 定期収集とローカル生成

GitHub Actionsは公開ニュースの候補と取得状況を、同じリポジトリのデータ用ブランチ（既定 `news-data`）の `data/YYYY-MM-DD.json` に保存します。日付はJSTです。同日の再収集は情報源単位で反映し、取得できなかった情報源に以前の候補があれば、新しい対象期間に入るものを保持します。今回の取得結果は `last_attempt` で確認できます。候補の内容が同じ場合は処理IDを維持します。別の日のファイルを削除する処理はありません。

公開データに保存するのは、原典候補の公開URL、日時、識別子、取得できた深刻度や悪用情報、情報源ごとの件数と結果です。記事本文・見出し・生のエラー出力は保存しません。`config/sources.json` の `archive_hosts` と `archive_path` で公開記事の形式を指定し、一致しないURLは保存しません。外部記事へのリンクは、利用できる場合は情報源の公開パーマリンクに置き換えます。候補選別では悪用情報、深刻度、識別子、日付を使います。

### GitHub側の設定

1. [収集ワークフロー](.github/workflows/collect-news.yml) の `on.schedule[0].cron` に決定した時刻を設定します。現在は例として **07:17 JST** です。`timezone: Asia/Tokyo` を設定しているため、cronの分・時は日本時間で指定します。
2. このワークフローを既定ブランチに反映し、同じリポジトリのブランチ一覧から `news-data` を作成します。名前を変更する場合は `settings.json` の `automation.data_branch` と一致させます。データ用ブランチには既定ブランチと異なる名前を指定します。
3. リポジトリの **Settings → Actions → General** で、ワークフローと `actions/checkout`、`actions/upload-artifact`、`actions/download-artifact` の利用を確認します。収集ジョブは `contents: read`、保存ジョブのみ `contents: write` です。ジョブ間の短期アーティファクトは受け渡し専用で、保存ジョブが形式と公開URLを再検証します。データ用ブランチにルールがある場合は、保存ジョブによる通常のコミットが可能か確認します。ChatGPT認証情報やGitHubの個人アクセストークンを登録する手順はありません。
4. GitHubの請求設定を確認します。標準Linuxランナーを使用します。プランの含有枠を超えて支払いが発生し得るアカウントでは、Actionsの超過課金が停止される設定（利用可能なら予算を `$0` にして **Stop usage when budget limit is reached** を選択）を確認してから有効にしてください。 [GitHub Actionsの課金](https://docs.github.com/en/billing/concepts/product-billing/github-actions) · [予算設定](https://docs.github.com/en/billing/how-tos/set-up-budgets)
5. **Settings → Secrets and variables → Actions → Variables** でリポジトリ変数 `TECH_NEWS_ENABLED` を `true` にします。有効化後は、**Actions → Collect tech news → Run workflow** で既定ブランチから手動実行し、`news-data` の日次JSONを確認できます。全件失敗は診断付きJSONの保存後にジョブを失敗として扱います。停止するには変数を削除するか `false` にします。 [GitHub Actionsのイベント仕様](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows)

### Mac側の設定

プロジェクトを開いたMacと同じユーザーで、最初にターミナルから確認します。

```sh
codex login status
git ls-remote origin refs/heads/news-data
python3 -m tech_news generate-batch
python3 -m tech_news read --latest-narration --script-only
```

ログイン状態は `Logged in using ChatGPT` が必要です。必要に応じてターミナルで `codex login` を実行し、ChatGPTアカウントでログインします。バッチは現在のローカル認証を使い、APIキー方式への切り替えはありません。アカウントでクレジットの自動追加購入が有効な場合は、追加課金を避けるために利用前にオフにします。Gitは `origin` と設定したデータ用ブランチを使います。SSHを利用する場合は、同じmacOSユーザーの非対話実行で認証できる状態にしてください。 [Codexの認証](https://learn.chatgpt.com/docs/auth?surface=cli) · [非対話モード](https://learn.chatgpt.com/docs/non-interactive-mode) · [ChatGPTのクレジット設定](https://help.openai.com/en/articles/12642688-using-credits-for-flexible-usage-in-chatgpt-personal-plans)

Mac側の定期実行を登録する場合は、希望時刻を指定してユーザーのLaunchAgentを作ります。以下の **08:15** は例です。GitHub側の収集時間と遅延を考慮して設定してください。`launchd`の時刻はMacのシステム時間帯を使います。MacをJST以外で使う場合は現地時刻に換算します。

定期生成はCodexのユーザー設定を読み込まず、Web閲覧を中心とした制限付きのセッションで実行します。既存のログインが特定の認証ストアを使用している場合は、`automation.codex_auth_store` に `file`、`keyring`、`auto` のいずれかを指定できます。既定の `null` ではCodexの既定値を使用します。認証情報そのものを設定に書く必要はありません。

```sh
mkdir -p "$HOME/Library/LaunchAgents"
agent="$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
python3 -m tech_news launch-agent --hour 8 --minute 15 > "$agent"
plutil -lint "$agent"
launchctl bootstrap "gui/$(id -u)" "$agent"
```

登録済みの設定を変更・停止する場合は、先に `launchctl bootout "gui/$(id -u)" "$agent"` を実行します。ログは `.work/news-batch.out.log` と `.work/news-batch.err.log` に出ます。Macの電源が切れている間は定期実行できません。 [Appleの定期ジョブ仕様](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/ScheduledJobs.html)

未処理データは古い日付から処理し、1回の上限は `automation.max_batches_per_run`（既定2件）です。既定では保管済みの未処理データに経過時間の上限を設けず、古いデータを生成した場合もレポートに元の対象期間を表示します。対象を絞る場合は `automation.max_data_age_hours` を設定できます。

定期生成は収集の到着待ちを既定30分、認証エラー（終了コード10）を60分、利用上限（終了コード11）を360分で再確認します。設定値は `automation` にあります。`generate-batch` の手動実行では、再ログイン後などに定期実行の待機時間を待たず処理できます。失敗時は処理済みにせず、生成できたレポートと原稿は保持します。

自動レポートでは、Codexの公開ページ閲覧イベントと一次出典URLを照合します。一次出典または続報の根拠ページを照合できない記事は掲載しません。閲覧イベントとの照合で確認できるのはURLです。記事の記述や対策の正確性は、レポート中の出典で確認してください。

### スキルから使う

Orcaで同じローカルのプロジェクトを開き、`$tech-news-read 最新ニュースを読み上げてください` と入力すると、生成済み原稿と保存済みレポートの日時を比較します。「最新の生成済み原稿」と明示すると原稿だけから選びます。原稿を指定する場合は `narration/YYYY-MM-DD_HHmmss.txt` を、レポートを指定する場合は `reports/YYYY-MM-DD_HHmmss.md` を渡します。`--script-only` による原稿表示、`--save-audio` によるAIFF保存も利用できます。作成バッチは原稿までを保存するので、音声再生は起動しません。

手動でニュースを調べる場合は、引き続き `$tech-news-report 直近のITニュースをまとめてください` と入力します。自動生成と手動生成には共通の掲載基準を適用し、既存レポートの履歴で掲載済みニュースを判定します。
