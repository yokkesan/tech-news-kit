# Dockerで日次レポートを作成する

GitHub Actionsが候補を収集し、`report-submissions` の `data/YYYY-MM-DD.json` に保存します。ローカルのDockerでPython CLIを起動し、対象日のレポートを同ブランチに保存します。既存の定期マージはレポートを `main` に反映します。

対象日と生成開始時刻は日本時間（Asia/Tokyo）で判定します。生成の初期開始時刻は06:00です。日次データの保存が遅れた場合は、生成側が次の確認まで待ちます。

## 初回起動

検証対象は Apple Silicon の Mac、Docker Desktop の Linux コンテナ、Docker Engine 29.10.2 です。Docker の既定プロファイルでは Bubblewrap に必要なシステムコールが拒否されるため、固定版の [Moby の既定プロファイル](https://github.com/moby/profiles/blob/8c7b0d245fcc96dcb12ded02e1c2a976933cda90/seccomp/default.json) から、この Compose サービス専用のプロファイルを作ります。

追加する許可は、ユーザー名前空間を指定した `clone` と `unshare`、および `mount`、`umount2`、`pivot_root` です。サービスは非 root で動作し、Codex は読み取り専用サンドボックス内で実行されます。この Mac では、サンドボックス内のコマンドが起動し、サンドボックス外で書き込める `/state` への書き込みがサンドボックス内で拒否されることを確認しました。

Compose はホストの SSH 認証をコンテナに渡しません。この構成では GitHub への自動保存に必要な認証が未設定のため、定期生成の起動は保留します。

開始日は初回起動時のJSTの日付を保存します。それ以降、停止中に未処理だった日付を古い順に確認します。特定日の生成に失敗した場合は、その日を未完了のまま残して後続日を処理します。認証切れと利用上限は全日共通のため、次の確認まで生成を保留します。初回だけ過去の日付から確認する場合は、常駐を起動する前に `docker compose run --rm daily-reports --once --first-day YYYY-MM-DD` を実行します。

Gitの認証や競合で保存に失敗した場合、実行用のチェックアウトと保留中のレポートはボリュームに残ります。同じ収集データに対する再試行では、既存CLIが保存済みレポートを再利用します。Gitの競合が続く場合はログを確認し、常駐処理を止めてから実行用チェックアウトを復旧してください。

## 確認方法

このMacのDockerで、固定のCodex応答を使い、スケジューラーからMarkdownを生成して隔離した `report-submissions` に保存できることと、同じ日を再実行しても追加生成されないことを確認しました。実アカウントでは、2026年12月26日分の収集データから1件掲載のMarkdownを生成し、検証用のローカルGitブランチ `report-submissions` への保存を確認しました。GitHubへの本番反映は、次の手順で確認します。

1. 検証用リポジトリの収集済みの日を対象に実行し、作成されたMarkdownの内容と `report-submissions` のコミットを確認します。
2. コンテナを再起動し、同じ対象日に新しいレポートが増えないことを確認します。
3. GitHub Actionsの `Merge submitted tech news reports` の実行後、`main` の `reports/` に同じレポートが反映されていることを確認します。

MacまたはDockerが停止している間は処理が保留されます。再開すると同じボリュームを使用して処理を続けます。

## DockerでWebエディターを使う

定期生成サービスのセットアップ後、同じComposeプロジェクトで `web-editor` を起動します。定期生成と同じDeploy KeyおよびGit著者情報を、起動するComposeプロセスに渡してください。既存の実行用チェックアウトとCodex認証用ボリュームを使用します。

```sh
docker compose -p docker-ssh-auth up -d --build --no-deps web-editor
docker compose -p docker-ssh-auth logs --tail 10 web-editor
```

ログに表示されたトークン付きURLを開いてください。ホストの `127.0.0.1:8787` からアクセスできます。
