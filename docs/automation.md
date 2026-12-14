# 自動実行

GitHub Actionsは毎日 **04:17 JST** にニュース候補を収集します。送信済みのレポートは毎日 **01:17 JST** に検証して `main` へマージします。レポート生成はCLI・Codexスキル・Webエディターから手動で実行します。

定期収集にはGitHub Actionsを有効にしたリポジトリと、同じリポジトリ内のデータ用ブランチが必要です。ジョブは `ubuntu-latest` で実行されます。

日次データからの手動生成には、Gitリモートへの非対話接続と、Web検索・非対話実行が使えるCodex CLIのChatGPTログインが必要です。

## GitHub Actionsで定期収集を有効にする

1. リポジトリの既定ブランチ `main` に [collect-news.yml](../.github/workflows/collect-news.yml) があることを確認します。収集時刻を変更する場合は、`timezone: Asia/Tokyo` を基準に `on.schedule` の `cron` を編集します。[GitHub Actionsのスケジュール仕様](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule)
2. 最新の `main` を起点に、同じリポジトリに `daily-news-data` を作成します。データ用ブランチ名を変更する場合は、[自動実行の設定](configuration.md#日次データとレポート生成の設定)の `data_branch` と合わせます。
3. **Settings → Actions → General** でワークフローと使用するアクション（`checkout`、`setup-go`、`upload-artifact`、`download-artifact`）を許可します。保存ジョブの `GITHUB_TOKEN` でデータ用ブランチと `main` にpushできる必要があります。ブランチ保護やルールセットがpushを拒否した場合は、両ブランチへの更新が取り消され、実行は失敗します。
4. **Settings → Secrets and variables → Actions → Variables** で `TECH_NEWS_COMMIT_EMAIL` に集計対象のGitHubアカウントに紐づくメールアドレスを設定します。アドレスはGitのコミット情報に入るため、GitHubの `noreply` アドレスも利用できます。サマリーのコミットは、このアドレスを著者のメールアドレスに使い、GitHub Actions Botをコミッターに設定して、件名に `[automated]` を付けます。グラフへの反映には、フォーク元から独立したリポジトリの既定ブランチへのコミットや、アカウントとリポジトリの関係などの条件が適用されます。[GitHubのコントリビューション集計条件](https://docs.github.com/en/account-and-profile/reference/profile-contributions-reference#contribution-criteria-for-commits)
5. 同じ画面で `TECH_NEWS_ENABLED` を `true` に設定します。**Actions → Collect tech news → Run workflow** から `main` を選び、`daily-news-data` の `data/YYYY-MM-DD.json` と `main` の `summaries/YYYY-MM-DD.json` を確認します。収集を停止するには `TECH_NEWS_ENABLED` を削除するか `false` に変更します。

## 収集結果の保存

同日中の再収集で一部の情報源が失敗した場合は、正常に取得した候補を保存します。失敗または部分取得だった情報源については、対象期間内の既存候補も情報源ごとの上限まで保持します。全情報源が失敗した場合は、同日の保存済み候補を保持したうえで失敗状況を記録し、Actionsの実行結果を失敗にします。

日次サマリーには収集日時（JST）、保存候補の合計、情報源ごとの取得件数・保存件数・ステータス・理由コードを記録します。 `received` は公開データへの変換前の候補件数、`saved` は既存データと統合した後の件数です。日次データとサマリーにコミットがある場合は、両方をまとめて `git push --atomic` で反映します。時刻以外のサマリーの内容が変わらなければ、ワークフローはコミットを作成せず、各情報源の取得状況をActionsのログに出力します。

## 収集済みの日次データから手動生成する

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

生成に成功すると、同じ日時のレポート `reports/YYYY-MM-DD_HHmmss.md` と読み上げ原稿 `narration/YYYY-MM-DD_HHmmss.txt` が作成されます。古い日付から最大2件を処理します。特定日の生成は `generate-batch --date YYYY-MM-DD` を指定します。認証エラー（終了コード10）や利用上限（終了コード11）が解消したら再実行してください。

## 夜間マージを使う

- [merge-reports.yml](../.github/workflows/merge-reports.yml) が既定ブランチ `main` にあり、`TECH_NEWS_ENABLED` が `true` で、ワークフローの `GITHUB_TOKEN` で `main` にpushできることを確認します。
- 最初の `publish-report` またはWebの送信操作が `report-submissions` を作成します。送信するユーザーはそのブランチへのGit書き込み権限と、Gitの `user.name`・`user.email` が必要です。[GITHUB_TOKENの権限](https://docs.github.com/en/actions/how-tos/security-for-github-actions/security-guides/automatic-token-authentication)
- 実行を確認する場合は **Actions → Merge submitted tech news reports → Run workflow** で `main` を選びます。各送信コミットとマージ結果を検証し、`reports/` の有効なMarkdownの追加・更新を取り込みます。公開されるのは送信した本文です。
- 競合、重複、検証エラー、権限不足ではジョブが失敗し、送信用ブランチにコミットが残ります。マージの競合が発生した場合は、送信用ブランチの内容と `main` を比較し、保留する送信があれば別ブランチに退避してから、最新の `main` を基点に送信コミットを組み直します。ほかのワークフローが `main` を先に更新した場合は、最新の `main` で夜間マージを再実行できます。
- 反映後に別のクローン・ワークツリーで閲覧する場合は、`main` の更新を取り込みます。同名の未追跡レポートがある場合は、ローカルファイルを退避し、取り込んだ版と照合してください。

## 旧LaunchAgentを解除する

以前の手順でmacOSに定期生成を登録した場合は、登録済みのジョブを解除し、plistを削除します。

```sh
agent="$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
launchctl bootout "gui/$(id -u)" "$agent"
rm -i "$agent"
```

[READMEに戻る](../README.md)
