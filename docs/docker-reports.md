# Dockerで日次レポートを作成する

GitHub Actionsが候補を収集し、`report-submissions` の `data/YYYY-MM-DD.json` に保存します。ローカルのDockerで既存のGo CLIを起動し、対象日のレポートを同ブランチに保存します。既存の定期マージはレポートを `main` に反映します。

対象日と生成開始時刻は日本時間（Asia/Tokyo）で判定します。生成の初期開始時刻は06:00です。日次データの保存が遅れた場合は、生成側が次の確認まで待ちます。

## 初回起動

検証対象は Apple Silicon の Mac、Docker Desktop の Linux コンテナ、Docker Engine 29.10.2 です。Docker の既定プロファイルでは Bubblewrap に必要なシステムコールが拒否されるため、固定版の [Moby の既定プロファイル](https://github.com/moby/profiles/blob/8c7b0d245fcc96dcb12ded02e1c2a976933cda90/seccomp/default.json) から、この Compose サービス専用のプロファイルを作ります。

追加する許可は、ユーザー名前空間を指定した `clone` と `unshare`、および `mount`、`umount2`、`pivot_root` です。サービスは非 root で動作し、Codex は読み取り専用サンドボックス内で実行されます。この Mac では、サンドボックス内のコマンドが起動し、サンドボックス外で書き込める `/state` への書き込みがサンドボックス内で拒否されることを確認しました。

Docker EngineとComposeが稼働しているMacで、以下をリポジトリのルートから実行します。従来の GitHub 用 SSH 鍵を Mac の SSH エージェントに読み込んでください。コンテナは Docker Desktop のエージェント転送を使って `report-submissions` に push します。SSH 秘密鍵をコンテナにコピーする必要はありません。この Mac の Docker Desktop では転送ソケットがグループ 0 に属するため、非 root の実行ユーザーにその補助グループを設定しています。

```sh
export TECH_NEWS_GIT_NAME='Your Name'
export TECH_NEWS_GIT_EMAIL='your-github-email@example.com'
export TECH_NEWS_START_TIME=06:00
ssh-add -l
mkdir -p .work
ssh-keygen -F github.com | sed '/^#/d' > .work/github-known-hosts
test -s .work/github-known-hosts
python3 docker/prepare_seccomp.py
docker compose build daily-reports
docker compose run --rm --entrypoint git daily-reports \
  ls-remote --exit-code git@github.com:yokkesan/tech-news-kit.git refs/heads/report-submissions
docker compose run --rm --entrypoint codex daily-reports sandbox -- /usr/bin/true
docker compose run --rm --entrypoint codex daily-reports login --device-auth
docker compose run --rm --entrypoint codex daily-reports login status
docker compose up -d daily-reports
docker compose logs -f daily-reports
```

既定の接続先は本リポジトリです。検証用のGitHubリポジトリを使う場合は、起動前に `TECH_NEWS_REPOSITORY` にそのSSH URLを設定し、`docker compose -p tech-news-test` で別のプロジェクト名を使います。検証用リポジトリにも `report-submissions` と日次データが必要です。既にHTTPSで作った実行用チェックアウトを使う場合は、生成サービスを停止し、同じリポジトリのSSH URLにチェックアウトの `origin` を変更してから再開してください。

開始日は初回起動時のJSTの日付を保存します。それ以降、停止中に未処理だった日付を古い順に確認します。特定日の生成に失敗した場合は、その日を未完了のまま残して後続日を処理します。認証切れと利用上限は全日共通のため、次の確認まで生成を保留します。初回だけ過去の日付から確認する場合は、常駐を起動する前に `docker compose run --rm daily-reports --once --first-day YYYY-MM-DD` を実行します。

Gitの認証や競合で保存に失敗した場合、実行用のチェックアウトと保留中のレポートはボリュームに残ります。同じ収集データに対する再試行では、既存CLIが保存済みレポートを再利用します。Gitの競合が続く場合はログを確認し、常駐処理を止めてから実行用チェックアウトを復旧してください。

## 確認方法

このMacのDockerで、固定のCodex応答を使い、スケジューラーからMarkdownを生成して隔離した `report-submissions` に保存できることと、同じ日を再実行しても追加生成されないことを確認しました。実アカウントでは、2026年12月26日分の収集データから1件掲載のMarkdownを生成し、検証用のローカルGitブランチ `report-submissions` への保存を確認しました。GitHubへの本番反映は、次の手順で確認します。

1. 検証用リポジトリの収集済みの日を対象に実行し、作成されたMarkdownの内容と `report-submissions` のコミットを確認します。
2. コンテナを再起動し、同じ対象日に新しいレポートが増えないことを確認します。
3. GitHub Actionsの `Merge submitted tech news reports` の実行後、`main` の `reports/` に同じレポートが反映されていることを確認します。

MacまたはDockerが停止している間は処理が保留されます。再開すると同じボリュームを使用して処理を続けます。
