# 自動実行

GitHub Actionsは毎日 **04:17 JST** にニュース候補を収集します。実行専用ブランチ `report-submissions` のレポート差分は毎日 **01:17 JST** に検証して `main` へマージします。レポート生成はCLI・Codexスキル・Webエディターから手動で実行できます。ローカルのDockerで定期生成する場合は [Dockerで日次レポートを作成する](docker-reports.md) を参照してください。

定期収集にはGitHub Actionsを有効にしたリポジトリと、同じリポジトリ内の実行専用ブランチ `report-submissions` が必要です。ジョブは `ubuntu-latest` で実行されます。

日次データからの手動生成には、Gitリモートへの非対話接続と、Web検索・非対話実行が使えるCodex CLIのChatGPTログインが必要です。

## GitHub Actionsで定期収集を有効にする

1. リポジトリの既定ブランチ `main` に [collect-news.yml](../.github/workflows/collect-news.yml) があることを確認します。収集時刻を変更する場合は、`timezone: Asia/Tokyo` を基準に `on.schedule` の `cron` を編集します。[GitHub Actionsのスケジュール仕様](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule)
2. 同じリポジトリに実行専用ブランチ `report-submissions` を用意します。初期化の手順は [README](../README.md#セットアップ) を参照してください。
3. **Settings → Actions → General** でワークフローと使用するアクション（`checkout`、`setup-go`、`upload-artifact`、`download-artifact`）を許可します。保存ジョブの `GITHUB_TOKEN` で `report-submissions` と `main` にpushできる必要があります。ブランチ保護やルールセットがpushを拒否した場合は、両ブランチへの更新が取り消され、実行は失敗します。
4. **Settings → Secrets and variables → Actions → Variables** で `TECH_NEWS_COMMIT_EMAIL` に集計対象のGitHubアカウントに紐づくメールアドレスを設定します。アドレスはGitのコミット情報に入るため、GitHubの `noreply` アドレスも利用できます。サマリーのコミットは、このアドレスを著者のメールアドレスに使い、GitHub Actions Botをコミッターに設定して、件名に `[automated]` を付けます。グラフへの反映には、フォーク元から独立したリポジトリの既定ブランチへのコミットや、アカウントとリポジトリの関係などの条件が適用されます。[GitHubのコントリビューション集計条件](https://docs.github.com/en/account-and-profile/reference/profile-contributions-reference#contribution-criteria-for-commits)
5. 同じ画面で `TECH_NEWS_ENABLED` を `true` に設定します。**Actions → Collect tech news → Run workflow** から `main` を選び、`report-submissions` の `data/YYYY-MM-DD.json` と `main` の `summaries/YYYY-MM-DD.json` を確認します。収集を停止するには `TECH_NEWS_ENABLED` を削除するか `false` に変更します。

## 収集結果の保存

同日中の再収集で一部の情報源が失敗した場合は、正常に取得した候補を保存します。失敗または部分取得だった情報源については、対象期間内の既存候補も情報源ごとの上限まで保持します。全情報源が失敗した場合は、同日の保存済み候補を保持したうえで失敗状況を記録し、Actionsの実行結果を失敗にします。

日次サマリーには収集日時（JST）、保存候補の合計、情報源ごとの取得件数・保存件数・ステータス・理由コードを記録します。 `received` は公開データへの変換前の候補件数、`saved` は既存データと統合した後の件数です。日次データとサマリーにコミットがある場合は、両方をまとめて `git push --atomic` で反映します。各ブランチで変更があるファイルだけをコミットします。同時pushでブランチが進んだ場合は、最新の両ブランチに対して同じ収集結果を検証・適用し直し、最大3回まで試行します。

旧 `daily-news-data` の日次JSONは `report-submissions:data/` に移行しました。同日分で `main` のサマリーと一致しない旧 `news-data` の版は、原本を `data/legacy/news-data/` に保存しています。日次一覧と生成で使うのは `data/` 直下のファイルです。

## 収集済みの日次データから手動生成する

初回の収集後、実行専用ブランチ `report-submissions` のルートで次のコマンドを実行します。Codex CLIのログイン状態と実行専用ブランチへの接続を確認してください。Gitのリモート名を変更した場合は `ls-remote` の引数も合わせます。

```sh
codex login status
git ls-remote --exit-code origin refs/heads/report-submissions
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

- [merge-reports.yml](../.github/workflows/merge-reports.yml) が既定ブランチ `main` にあり、`TECH_NEWS_ENABLED` が `true` で、ワークフローの `GITHUB_TOKEN` で `main` にpushできることを確認します。[GITHUB_TOKENの権限](https://docs.github.com/en/actions/how-tos/security-for-github-actions/security-guides/automatic-token-authentication)
- 実行専用ブランチに自動コミット・pushされた `reports/` のMarkdownの追加・更新を検証し、`main` に三方向で適用します。収集データ、ソースコード、設定の差分は除外します。手動で確認する場合は **Actions → Merge submitted tech news reports → Run workflow** で `main` を選びます。
- 競合、重複、検証エラー、権限不足が発生した場合、`main` への反映を中断します。競合は実行専用ブランチで最新の `main` を同期して解消します。他の処理が先に `main` を更新した場合は、最新の `main` でワークフローを再実行できます。
- 反映済みの実行ブランチのコミットIDは、`main` の反映コミットに `Tech-News-Execution-Tip` として記録します。実行専用ブランチは履歴を保持して同期してください。

## 旧LaunchAgentを解除する

以前の手順でmacOSに定期生成を登録した場合は、登録済みのジョブを解除し、plistを削除します。

```sh
agent="$HOME/Library/LaunchAgents/local.tech-news-kit.generate.plist"
launchctl bootout "gui/$(id -u)" "$agent"
rm -i "$agent"
```

[READMEに戻る](../README.md)
