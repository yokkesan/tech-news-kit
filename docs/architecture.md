# システム設計

## 処理フロー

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

[日次データの保存と再収集の仕様](automation.md#収集結果の保存)

手動レポートでは、`collect` の収集結果をもとに一次情報を確認し、確認済みJSONとともに `report` に渡します。[入力と掲載の基準](../.agents/skills/tech-news-report/references/verified-input.md)

## レポート生成

定期生成は日次JSONの対象期間を引き継ぎます。レポート作成時は重要度で絞り込み、出典URLやCVE・GHSAなどの識別子で重複をまとめ、過去のレポートの掲載履歴も参照します。レポートには対象期間、記事の重要度、公開日時、一次出典を記載します。日付しか確認できなかった記事でも、閲覧した一次出典のURLが対象の公式フィードに掲載された記事URLと一致し、フィードの公開時刻が原典の日付と整合する場合は、その時刻を補います。時刻を確認できない場合は原典の日付を表示し、対象期間の境界に当たる記事にはその旨を添えます。

保存済みレポートの表示や読み上げは、[使い方とCLI](usage.md)を参照してください。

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
cmd/tech-news/                 Go CLIの入口
internal/news/                 収集、保存、レポート、音声と自動実行のGo実装
summaries/                     日次収集サマリー（main）
tech_news/                     互換性確認に使用する移行前の実装
tests/                         移行前の単体・回帰テスト
```

ローカル実行時に `.work/`（作業用JSON、バッチの状態、ログ）、`reports/`（Markdown）、`narration/`（テキスト）、`audio/`（AIFF）が必要に応じて作成されます。これらはGitの追跡対象外です。日次収集データはデータ用ブランチの `data/` に蓄積します。

## セキュリティ

- **収集先の制限** — 直接取得とリダイレクトは、情報源ごとの許可ホスト、公開IPアドレス、HTTPSに限定します。ZennとQiitaは候補・出典から除外します。
- **権限と保存範囲** — 収集ジョブは `contents: read`、保存ジョブは `contents: write` で動作します。保存ジョブは受け渡しデータの形式と公開URLを再検証します。日次JSONに含めるのは公開メタデータと取得状況に限り、記事本文・見出し・生のエラー出力は除きます。Codexの認証はローカルに置きます。
- **外部コンテンツの扱い** — 定期生成では、日次JSONをブランチのチェックアウトなしで読み取ります。外部ページは未信頼データとして扱い、Codexは読み取り専用・一時セッションで実行します。シェルなどの機能を無効化し、一次出典や続報の根拠URLをWeb閲覧イベントと照合します。レポートを利用する際は、記述や対策をリンク先の一次情報で確認してください。

## テスト

リポジトリのルートから実行します。テストは外部通信と実際の音声再生を必要としません。

```sh
go test ./...
go vet ./...
go test -race ./...
```

移行前の結果と照合する場合は `python3 -m unittest discover -s tests` を実行します。

| 移行前のテスト | 件数 | Go版で確認する主な項目 |
| --- | ---: | --- |
| `test_tech_news.py` | 27 | 18情報源のリクエストと収集結果、JST境界、重要度と重複、入力検証、AIFF |
| `test_automation.py` | 15 | 日次JSON、Git取得、Codex実行、原稿の復旧、plist |
| `test_review_regressions.py` | 16 | 部分・全件失敗時の保存、v1・v2、受け渡しの再検証、一次出典の照合、再試行 |
| `test_playback.py` | 4 | 排他ロック、子プロセスのキャンセル、管理ディレクトリの検証 |
| `test_view.py` | 3 | 最新・日付・ファイル指定、パスの検証、Markdownの原文表示 |

`internal/news/testdata/python-parity.json` は移行前の実装で生成した比較用データです。Goのテストでは、収集結果、日次JSONの識別子、Markdown、読み上げ原稿を同じ固定入力で照合します。

実環境での確認には、GitHub Actionsの初回実行とMacでの `generate-batch`、`read --latest-narration --script-only` を使います。[自動実行の手順](automation.md)

[READMEに戻る](../README.md)
