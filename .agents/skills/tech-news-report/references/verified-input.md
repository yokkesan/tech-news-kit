# 一次情報の確認と入力形式

## 検証の流れ

- 取得に失敗した情報源、候補が空だったHTMLの一覧、部分取得の情報源は、利用可能なら対象ドメインと期間を指定したWeb検索または `web_url` の公式一覧で補足します。検索結果の見出しと日付は手掛かりとして、公式記事や告知本体を開きます。実際に一覧または該当ページを確認した情報源のIDを `web_checked` に入れます。単に検索した場合や閲覧に失敗した場合は含めません。
- Hacker News、Lobsters、InfoQ、TLDR、Product Hunt、GitHub Trending、The Hacker Newsは話題の発見に使います。GitHub Trendingは該当リポジトリのReleasesや公式発表、TLDRは各号のリンク、Product Huntは製品の公式発表を確認します。原典を特定できない記事や公開日を確認できない記事は除外します。広告、購読、リンク短縮、コードやファイルをダウンロードするリンクは飛ばし、発行元を独立に探します。
- 影響するバージョンと修正版はベンダー告知を優先し、CVSSは出典と版を明示します。悪用確認はCISA KEVやベンダー等の根拠で確認します。PoC、再現手順、攻撃コードは取得・転載せず、防御に必要な事実と対策に絞ります。
- `published` は一次記事の公開日です。時刻がある場合はタイムゾーン付きISO 8601、日しか公表されない場合は `YYYY-MM-DD` を使います。日付のタイムゾーンが原典で確認できた場合だけ `published_zone` を追加します。続報では `event_date`、同様に必要なら `event_date_zone` を使います。取得日、コミュニティ投稿時刻、単なる更新日時は公開日の代用にできません。
- `kind` は `new`、`kev`（新規KEV追加）、`fix`（修正版の新規公開）、`update`（対応に影響する続報）のいずれかです。続報には `event_date`、`event_source`（名前と個別URL）、`event_key` が必須です。キーは同じ出来事に対して一定にし、KEVはCVE ID、修正版は製品と修正版番号、続報は発表を識別できる短い英数字のキーを用います。
- `topic_key` は複数の一次出典がある同一発表をまとめるキーです。製品と発表単位を識別できる英数字と `._:/+-` を使います。公開URLは個別記事を指定します。`supporting` は関連する裏付け資料の名前とURLを最大4件入れられます。
- `reach` は `broad`（多くのユーザーやサービスに影響）、`limited`、`unknown`。`effect` は `material`（運用、移行、安全性などへの具体的な影響）、`minor`、`unknown`。`action_required` は明示の対応が必要なら `true` とします。掲載枠を埋めるために判定を引き上げず、根拠のない場合は `unknown` を使用します。
- セキュリティ記事の `severity` は `critical`、`high`、`medium`、`low`、`unknown`。`exploitation` は `confirmed`、`not_reported`、`unknown`。識別子にはCVE・GHSA・JVNのIDを記録します。数値や対策が未公表の場合は、該当欄に「未公表」または「確認できず」と書きます。

## JSON例

以下は入力形式を示す架空の例です。

```json
{
  "web_checked": ["ipa"],
  "stories": [
    {
      "category": "security",
      "kind": "new",
      "title": "架空製品の修正版を公開",
      "published": "2026-12-12T09:45:00+09:00",
      "summary": "開発元が脆弱性を修正したバージョンを公開しました。",
      "impact": "対象バージョンを使用する環境で更新が必要です。",
      "primary": {"name": "開発元の告知", "url": "https://vendor.example.com/advisories/42"},
      "identifiers": ["CVE-2026-99999"],
      "topic_key": "vendor/product/advisory-42",
      "reach": "limited",
      "effect": "material",
      "action_required": true,
      "security": {
        "severity": "high",
        "severity_detail": "CVSS 3.1で8.1（開発元）",
        "exploitation": "unknown",
        "affected": "製品のバージョン1.2から1.4",
        "mitigation": "バージョン1.5へ更新"
      }
    }
  ]
}
```
