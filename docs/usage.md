# 使い方とCLI

実行専用ブランチ `report-submissions` のリポジトリルートで操作します。ユーザー向けのコマンドは `main` や作業ブランチ、detached HEADで実行すると、対象ブランチを案内するエラーを返します。Go 1.27.5でCLIをビルドします。設定はリポジトリ内の `config/` から読み込みます。

```sh
go build -o .work/bin/tech-news ./cmd/tech-news
./.work/bin/tech-news --help
```

## 実行専用ブランチを同期する

```sh
./.work/bin/tech-news sync
go build -o .work/bin/tech-news ./cmd/tech-news
```

`sync` は他の利用者が更新したリモートの `report-submissions` を取り込み、続けてリモートの `main` の変更を取り込んでpushします。旧版から移行する場合は、最初だけ実行専用ブランチで `git fetch origin` と `git merge origin/main` を実行し、Go CLIをビルドしてください。Webを利用する場合は同期後にWebも再ビルドし、サーバーを再起動します。

定期収集との同時更新は、収集データだけが更新されていれば自動で取り込んで再試行します。認証やレポートの同時更新でpushに失敗しても、レポートと作成済みのローカルコミットは残ります。認証を確認して `sync` を実行してください。同じ箇所が更新されていた場合は `git status` を確認し、両方の変更を反映した内容を保存して、`git add` と `git commit` でマージを完了してから `sync` を再実行します。同じ収集データから別々のレポートが作成された場合は、残す版を確認して重複を解消してください。

## Codexスキル

リポジトリをCodex CLIまたはIDE拡張で開くと、同梱の `.agents/skills/` が読み込まれます。スキルは名前を入力するか、`$` のメニューから選べます。[Codexのスキル配置と呼び出し](https://learn.chatgpt.com/docs/build-skills)

| Codexへの入力例 | 動作 |
| --- | --- |
| `$tech-news-report 直近48時間のニュースをまとめてください` | 候補を手動収集し、一次情報を確認してMarkdownを `reports/` に保存 |
| `$tech-news-view` | 最新の保存済みレポートを表示 |
| `$tech-news-view 2026-12-12` | 指定した生成日（JST）の最新レポートを表示 |
| `$tech-news-view 2026-12-12_081500.md` | 指定ファイルのレポートを表示 |
| `$tech-news-read 最新ニュースを読み上げてください` | 最新のレポートまたは原稿を再生 |
| `$tech-news-read 最新の生成済み原稿を表示してください` | 原稿だけを対象に最新のものを表示 |
| `$tech-news-read 最新ニュースを音声ファイルに保存してください` | AIFFを `audio/` に保存 |
| `$tech-news-stop` | 同じワークスペースで再生中の読み上げを停止 |

## CLIで手動収集・レポート作成

CLIで対象期間や情報源を指定して候補を集めることもできます。

```sh
./.work/bin/tech-news collect --hours 48 --source cisa-kev --source github-changelog
```

収集結果は `.work/collect-*.json` に保存されます。自分で一次情報を確認した場合は、[入力仕様](../.agents/skills/tech-news-report/references/verified-input.md)に沿ったJSONを `.work/` に作成し、収集結果と確認済みJSONのファイル名を渡します。

```sh
./.work/bin/tech-news report --collection collect-REPLACE.json --verified verified-REPLACE.json
```

`collect-REPLACE.json` と `verified-REPLACE.json` は実際のファイル名に置き換えてください。

## CLIでレポート表示・読み上げ

再生とAIFF保存にはmacOS 13以降とインストール済みの日本語音声が必要です。原稿表示はLinuxでも利用できます。

| 操作 | CLI |
| --- | --- |
| 最新のレポートを表示 | `./.work/bin/tech-news view` |
| 指定した生成日（JST）の最新レポートを表示 | `./.work/bin/tech-news view 2026-12-12` |
| 指定ファイルを表示 | `./.work/bin/tech-news view reports/2026-12-12_081500.md` |
| 最新のレポートまたは原稿を再生 | `./.work/bin/tech-news read` |
| 同じワークスペースで再生中のニュースを停止 | `./.work/bin/tech-news stop` |
| 最新の生成済み原稿を表示 | `./.work/bin/tech-news read --latest-narration --script-only` |
| 最新の生成済み原稿をAIFFで保存 | `./.work/bin/tech-news read --latest-narration --save-audio` |

`view` は作業中のワークスペースの `reports/` にあるMarkdownをそのまま表示します。該当ファイルがなければ、その旨を表示します。

`generate-batch` は原稿の保存まで行います。音声を聞くには `read` を実行します。対象を省略すると、保存済みのレポートと原稿をファイル名の日時で比較して選びます。同じ日時のペアがある場合はレポートの本文から読み上げ原稿を作成します。対象を指定する場合は `reports/<レポート名>.md` または `narration/<原稿名>.txt` を渡します。利用可能な日本語音声は `say -v '?'` で確認できます。

`read` は音声をバックグラウンドで生成・再生します。再生を開始したあともCodexで次の操作ができます。同じワークスペースで同時に再生できるニュースは1件です。開始したワークスペースで `stop` または `$tech-news-stop` を実行すると、別の原稿を再生できるようになります。開始メッセージのあとに音声が出ない場合は `.work/playback/error.log` を確認してください。

## 日次収集データから手動生成する

```sh
./.work/bin/tech-news generate-batch --date YYYY-MM-DD
```

`--date` にはJSTの収集日を指定します。省略すると未処理データを古い日付から処理します。レポートのファイル名は生成した日時を表します。保存時にMarkdownを `report-submissions` へ自動コミット・pushします。公開リポジトリでは保存したMarkdownも公開されます。[認証・夜間マージの設定](automation.md)

## Webエディターで生成・編集する

1. [READMEの手順](../README.md#webエディターを使う場合)でWebエディターを起動し、表示されたURLを開きます。ポートを変える場合は `tech-news web --port 8788` を指定します。
2. **収集データ**で取得状況を確認します。**収集データを更新**を押すと、日次データの詳細で情報源別の候補を確認できます。
3. **レポート → 新規生成**で収集日を選びます。生成にはChatGPTにログイン済みのCodex CLIが必要です。保存済みレポートの一覧・閲覧・編集は起動直後から使えます。
4. **編集**でMarkdownを変更し、プレビューを確認して**保存**します。CLIと同じ `reports/` に保存され、実行専用ブランチへ自動コミット・pushされます。編集開始後に同じワークツリーで更新があった場合は、現在の編集を退避して最新の内容を開き直してください。pushの失敗が表示された場合は、ローカルに保存済みの内容を `sync` で再反映できます。
5. **読み上げ**はMac側の音声で再生されます。画面下の**読み上げを停止**で止められます。

**設定**で保存した収集期間、掲載数、重要度、音声名・速度は、次回のローカルCLIとWebの処理で使用されます。設定ファイルはレポートの自動コミット対象に含まれません。日次データを使う生成の対象期間は、すでに収集されたデータの期間です。テーマはブラウザーに保存されます。

[READMEに戻る](../README.md)
