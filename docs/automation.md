# 自動実行

GitHub Actionsは毎日 **04:17 JST** にニュース候補を収集します。Macでは、下記の登録例で **05:00 JST** から日次データをもとにレポートを生成します。

定期収集にはGitHub Actionsを有効にしたリポジトリと、同じリポジトリ内のデータ用ブランチが必要です。ジョブは `ubuntu-latest` で実行されます。

定期生成にはmacOS、Git、Web検索と非対話実行が使えるCodex CLI、ChatGPTログイン、Gitリモートへの非対話接続が必要です。

## GitHub Actionsで定期収集を有効にする

1. リポジトリの既定ブランチ `main` に [collect-news.yml](../.github/workflows/collect-news.yml) があることを確認します。収集時刻を変更する場合は、`timezone: Asia/Tokyo` を基準に `on.schedule` の `cron` を編集します。[GitHub Actionsのスケジュール仕様](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule)
2. 最新の `main` を起点に、同じリポジトリに `daily-news-data` を作成します。データ用ブランチ名を変更する場合は、[自動実行の設定](configuration.md#自動実行の設定)の `data_branch` と合わせます。
3. **Settings → Actions → General** でワークフローと使用するアクション（`checkout`、`setup-go`、`upload-artifact`、`download-artifact`）を許可します。保存ジョブの `GITHUB_TOKEN` でデータ用ブランチと `main` にpushできる必要があります。ブランチ保護やルールセットがpushを拒否した場合は、両ブランチへの更新が取り消され、実行は失敗します。
4. **Settings → Secrets and variables → Actions → Variables** で `TECH_NEWS_COMMIT_EMAIL` に集計対象のGitHubアカウントに紐づくメールアドレスを設定します。アドレスはGitのコミット情報に入るため、GitHubの `noreply` アドレスも利用できます。サマリーのコミットは、このアドレスを著者のメールアドレスに使い、GitHub Actions Botをコミッターに設定して、件名に `[automated]` を付けます。グラフへの反映には、フォーク元から独立したリポジトリの既定ブランチへのコミットや、アカウントとリポジトリの関係などの条件が適用されます。[GitHubのコントリビューション集計条件](https://docs.github.com/en/account-and-profile/reference/profile-contributions-reference#contribution-criteria-for-commits)
5. 同じ画面で `TECH_NEWS_ENABLED` を `true` に設定します。**Actions → Collect tech news → Run workflow** から `main` を選び、`daily-news-data` の `data/YYYY-MM-DD.json` と `main` の `summaries/YYYY-MM-DD.json` を確認します。収集を停止するには `TECH_NEWS_ENABLED` を削除するか `false` に変更します。

## 収集結果の保存

同日中の再収集で一部の情報源が失敗した場合は、正常に取得した候補を保存します。失敗または部分取得だった情報源については、対象期間内の既存候補も情報源ごとの上限まで保持します。全情報源が失敗した場合は、同日の保存済み候補を保持したうえで失敗状況を記録し、Actionsの実行結果を失敗にします。

日次サマリーには収集日時（JST）、保存候補の合計、情報源ごとの取得件数・保存件数・ステータス・理由コードを記録します。 `received` は公開データへの変換前の候補件数、`saved` は既存データと統合した後の件数です。日次データとサマリーにコミットがある場合は、両方をまとめて `git push --atomic` で反映します。時刻以外のサマリーの内容が変わらなければ、ワークフローはコミットを作成せず、各情報源の取得状況をActionsのログに出力します。

## Macで手動生成を確認する

初回の収集後、収集を設定したリポジトリをクローンし、そのルートで次のコマンドを実行します。Codex CLIのログイン状態とデータ用ブランチへの接続を確認してください。Gitのリモート名やブランチ名を変更した場合は `ls-remote` の引数も合わせます。

```sh
codex login status
git ls-remote --exit-code origin refs/heads/daily-news-data
```

ログイン状態が `Logged in using ChatGPT` になるよう、必要に応じて `codex login` でChatGPTにログインします。[Codexの認証](https://learn.chatgpt.com/docs/auth?surface=cli)

Go CLIをビルドし、日次データからレポートと原稿を生成します。

```sh
go build -o .work/bin/tech-news ./cmd/tech-news
./.work/bin/tech-news generate-batch
./.work/bin/tech-news read --latest-narration --script-only
```

生成に成功すると、同じ日時のレポート `reports/YYYY-MM-DD_HHmmss.md` と読み上げ原稿 `narration/YYYY-MM-DD_HHmmss.txt` が作成されます。生成を確認してからLaunchAgentを登録します。

## Macで定期生成を登録する

LaunchAgentは登録したユーザーのログインセッションで、Macのローカル時刻を基準に動作します。plistにはビルド済みバイナリの絶対パスが入ります。Python版のLaunchAgentから移行する場合は、登録済みの設定を下記の `bootout` で解除してから、現在の開始時刻を指定して再登録します。次の指定はMacのタイムゾーンが日本時間の場合の例です。[Appleの定期ジョブ仕様](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/ScheduledJobs.html)

```sh
mkdir -p "$HOME/Library/LaunchAgents"
agent="$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
./.work/bin/tech-news launch-agent --hour 5 --minute 0 > "$agent" &&
  plutil -lint "$agent" &&
  launchctl bootstrap "gui/$(id -u)" "$agent"
```

ログは `.work/news-batch.out.log` と `.work/news-batch.err.log` に出力されます。停止や設定変更の前には次のコマンドで登録を解除します。設定変更後は上のコマンドで再登録します。

```sh
launchctl bootout "gui/$(id -u)" "$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
```

## 処理順と再試行

未処理の日次データを古い日付から処理します。既定では1回につき最大2件を処理し、対象データの経過時間に上限を設けません。LaunchAgentは指定した開始時刻に加えて既定で30分間隔で起動し、開始時刻や再試行時刻を確認します。認証エラー（終了コード10）では既定60分、利用上限到達（終了コード11）では既定360分待って再試行します。

すぐに処理したいときは、リポジトリのルートで `./.work/bin/tech-news generate-batch` を実行すると、定期実行の待機時間を経ずに処理できます。[自動実行の設定と既定値](configuration.md#自動実行の設定)

[READMEに戻る](../README.md)
