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

- レポートには対象期間、作成日時、重要度、公開日時、一次出典を記載します。時刻・タイムゾーンが公表されていない場合は原典の日付を表示し、期間境界の項目にその旨を付記します。KEV追加や修正版の公開は初出日と別に記載します。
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
