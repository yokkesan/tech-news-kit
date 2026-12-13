# 設定と情報収集先

## 設定ファイル

| ファイル | 主な設定 |
| --- | --- |
| [config/settings.json](../config/settings.json) | 対象期間 `lookback_hours`（24時間）、掲載上限 `max_stories`（12件）、最低重要度 `minimum_importance`（`medium` または `high`、既定は `medium`）、除外ドメイン、通信サイズ `requests.max_bytes`（8 MiB）、タイムアウト `requests.timeout_seconds`（6秒）、並列数 `requests.workers`（6）、音声名と話速（`Kyoko`・180）。`timezone` は `Asia/Tokyo` 固定。 |
| [config/sources.json](../config/sources.json) | `enabled` と `limit` で情報源の有効化と候補数を設定。`allowed_hosts` は取得先、`archive_hosts`・`archive_path` は日次JSONに保存できるURLを制限します。`publisher_timestamps` はフィードの公開時刻を利用する設定で、既定では GitHub Changelog に指定されています。 |
| [config/verified-schema.json](../config/verified-schema.json) | 定期生成が `codex exec` の出力に要求するJSONスキーマ。 |

### 自動実行の設定

`settings.json` の `automation` に次の設定があります。

| 項目 | 既定値 | 用途 |
| --- | --- | --- |
| `git_remote` | `origin` | ローカル生成が日次JSONを取得するGitリモート |
| `data_branch` | `daily-news-data` | 日次JSONを保存・取得するブランチ |
| `max_data_age_hours` | `null` | 処理対象データの最大経過時間。 `null` は上限なし |
| `max_batches_per_run` | `2` | 1回の生成で処理する日次データの上限 |
| `delay_retry_minutes` | `30` | LaunchAgentの起動間隔と、データ待ちなどの再試行間隔 |
| `auth_retry_minutes` | `60` | 認証エラー時の再試行間隔 |
| `limit_retry_minutes` | `360` | 利用上限到達時の再試行間隔 |
| `candidate_limit` | `100` | Codexに渡す候補数の上限 |
| `git_timeout_seconds` | `90` | Gitコマンドのタイムアウト（秒） |
| `codex_timeout_seconds` | `900` | Codexによる確認のタイムアウト（秒） |
| `codex_auth_store` | `null` | Codexの認証情報の保存先。既存のログインに合わせて `file`、`keyring`、`auto` を指定できます。 `null` はCodexの既定値を使います。 |

`delay_retry_minutes` を変更した場合は、[LaunchAgentを再生成して登録](automation.md#macで定期生成を登録する)してください。

## 情報収集先一覧

[sources.json](../config/sources.json) に定義された18件は、既定ですべて有効です。`ID` は手動収集時の `--source` に指定できます。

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

[READMEに戻る](../README.md)
