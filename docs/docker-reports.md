# Dockerで日次レポートを作成する

GitHub Actionsが候補を収集し、`report-submissions` の `data/YYYY-MM-DD.json` に保存します。ローカルのDockerで既存のGo CLIを起動し、対象日のレポートを同ブランチに保存します。既存の定期マージはレポートを `main` に反映します。

対象日と生成開始時刻は日本時間（Asia/Tokyo）で判定します。生成の初期開始時刻は06:00です。日次データの保存が遅れた場合は、生成側が次の確認まで待ちます。

## 初回起動

起動前に、Docker内でCodexの読み取り専用サンドボックスが動くことを確認してください。このMacのDocker Desktopの既定設定では、イメージのビルドは成功しましたが、Bubblewrapがユーザー名前空間を作成できず、サンドボックスの起動に失敗しました。この状態では定期生成を開始できません。

Docker EngineとComposeが稼働しているMacで、以下をリポジトリのルートから実行します。GitHubの対象リポジトリで `report-submissions` に書き込めるトークンを用意し、シェルの `TECH_NEWS_GITHUB_TOKEN` に設定します。Composeはこの値をコンテナのシークレットファイルとして渡します。

```sh
export TECH_NEWS_GIT_NAME='Your Name'
export TECH_NEWS_GIT_EMAIL='your-github-email@example.com'
export TECH_NEWS_START_TIME=06:00
docker compose build daily-reports
docker compose run --rm --entrypoint codex daily-reports sandbox linux -- /usr/bin/true
docker compose run --rm --entrypoint codex daily-reports login --device-auth
docker compose run --rm --entrypoint codex daily-reports login status
docker compose up -d daily-reports
docker compose logs -f daily-reports
```

既定の接続先は本リポジトリです。検証用のGitHubリポジトリを使う場合は、起動前に `TECH_NEWS_REPOSITORY` にそのHTTPS URLを設定し、`docker compose -p tech-news-test` で別のプロジェクト名を使います。検証用リポジトリにも `report-submissions` と日次データが必要です。

開始日は初回起動時のJSTの日付を保存します。それ以降、停止中に未処理だった日付を古い順に確認します。初回だけ過去の日付から確認する場合は、常駐を起動する前に `docker compose run --rm daily-reports --once --first-day YYYY-MM-DD` を実行します。

Gitの認証や競合で保存に失敗した場合、実行用のチェックアウトと保留中のレポートはボリュームに残ります。同じ収集データに対する再試行では、既存CLIが保存済みレポートを再利用します。Gitの競合が続く場合はログを確認し、常駐処理を止めてから実行用チェックアウトを復旧してください。

## 確認方法

1. 検証用リポジトリの収集済みの日を対象に実行し、作成されたMarkdownの内容と `report-submissions` のコミットを確認します。
2. コンテナを再起動し、同じ対象日に新しいレポートが増えないことを確認します。
3. GitHub Actionsの `Merge submitted tech news reports` の実行後、`main` の `reports/` に同じレポートが反映されていることを確認します。

MacまたはDockerが停止している間は処理が保留されます。再開すると同じボリュームを使用して処理を続けます。
