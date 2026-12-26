# Dockerで日次レポートを作成する

GitHub Actionsが候補を収集し、`report-submissions` の `data/YYYY-MM-DD.json` に保存します。ローカルのDockerで既存のGo CLIを起動し、対象日のレポートを同ブランチに保存します。既存の定期マージはレポートを `main` に反映します。

対象日と生成開始時刻は日本時間（Asia/Tokyo）で判定します。生成の初期開始時刻は06:00です。日次データの保存が遅れた場合は、生成側が次の確認まで待ちます。
