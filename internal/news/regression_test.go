package news

import (
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCollectionFallbackAndPublisherDates(t *testing.T) {
	cfg, sources := testConfig(t)
	_, now := testFixture(t)
	start := now.Add(-24 * time.Hour)
	choose := func(id string) source {
		return sources[slices.IndexFunc(sources, func(s source) bool { return s.ID == id })]
	}
	t.Run("official_mirror", func(t *testing.T) {
		s := choose("cisa-kev")
		get := func(target *url.URL, _ string) ([]byte, *url.URL, error) {
			if target.String() == s.URL {
				return nil, nil, errors.New("HTTP 403")
			}
			if target.String() != *s.Mirror {
				t.Fatalf("unexpected target %s", target)
			}
			return []byte(`{"vulnerabilities":[]}`), target, nil
		}
		row := collectSource(s, cfg, start, now, get)
		if row["status"] != "fallback" || len(arr(row["candidates"])) != 0 {
			t.Fatalf("mirror: %#v", row)
		}
	})
	t.Run("nvd_priority_before_limiting", func(t *testing.T) {
		s := choose("nvd")
		s.Limit = 1
		get := func(target *url.URL, _ string) ([]byte, *url.URL, error) {
			return []byte(`{"totalResults":2,"vulnerabilities":[
				{"cve":{"id":"CVE-2026-1001","published":"2026-12-12T04:00:00","metrics":{"v31":[{"cvssData":{"baseScore":9.7}}]}}},
				{"cve":{"id":"CVE-2026-1002","published":"2026-12-12T04:00:00","cisaExploitAdd":"2026-12-12","metrics":{"v31":[{"cvssData":{"baseScore":5.0}}]}}}
			]}`), target, nil
		}
		rows, partial, err := apiRows(get, s, cfg, start, now)
		if err != nil || !partial || len(rows) != 1 || str(obj(rows[0])["reference"]) != "CVE-2026-1002" {
			t.Fatalf("NVD: %v %v %v", rows, partial, err)
		}
	})
	t.Run("atom_publisher_and_recent_update", func(t *testing.T) {
		s := choose("github-changelog")
		get := func(target *url.URL, _ string) ([]byte, *url.URL, error) {
			return []byte(`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Update</title>
			   <link rel="related" href="https://example.com/other"/><link href="http://github.blog/changelog/latest/"/>
			   <published>2026-12-01T04:00:00Z</published><updated>2026-12-12T04:00:00Z</updated></entry>
			   <entry><title>Excluded <b>content</b></title><link href="https://qiita.com/fixture"/></entry>
			</feed>`), target, nil
		}
		rows, err := feedRows(get, s, cfg, start, now)
		if err != nil || len(rows) != 1 {
			t.Fatalf("Atom: %v %v", rows, err)
		}
		row := obj(rows[0])
		if row["url"] != "https://github.blog/changelog/latest/" || row["date_kind"] != "updated" ||
			row["source_datetime"] != "2026-12-12T13:00:00+09:00" {
			t.Fatalf("candidate: %#v", row)
		}
	})
}
func TestReportSelectionCompatibility(t *testing.T) {
	cfg, _ := testConfig(t)
	fixture, now := testFixture(t)
	input := obj(fixture["report"])
	raw := arr(obj(input["verified"])["stories"])
	ordinary, err := readStory(obj(raw[0]), cfg, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	critical, err := readStory(obj(raw[1]), cfg, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Stories = 1
	selected, _ := selectStories([]story{*ordinary, *critical}, cfg, nil)
	if len(selected) != 1 || selected[0].kind != "kev" {
		t.Fatalf("ranked stories: %+v", selected)
	}
	cfg.Stories = 12
	a, b := *critical, *critical
	a.kind, b.kind = "fix", "fix"
	a.eventKey, b.eventKey = "vendor-a", "vendor-b"
	a.primary.address = "https://example.com/releases/a"
	b.primary.address = "https://example.com/releases/b"
	fixes, hashes := selectStories([]story{a, b}, cfg, nil)
	if len(fixes) != 2 || len(hashes) != 4 {
		t.Fatalf("separate fixes: %v %v", fixes, hashes)
	}
	cfg.Importance = "high"
	selected, _ = selectStories([]story{*ordinary}, cfg, nil)
	if len(selected) != 0 {
		t.Fatal("medium importance passed high minimum")
	}
	bad := []object{
		{"primary": object{"name": "fixture", "url": "https://qiita.com/fixture"}},
		{"primary": object{"name": "fixture", "url": "https://example.com"}, "published": "2026-12-12T10:00:00", "kind": "new", "category": "ai"},
		{"primary": object{"name": "fixture", "url": "https://example.com"}, "published": "2026-12-12T10:00:00+09:00", "kind": "update", "category": "ai", "event_date": "2026-12-11T10:00:00+09:00", "event_key": "fixture"},
	}
	for _, row := range bad {
		if _, err := readStory(row, cfg, now.Add(-24*time.Hour), now); err == nil {
			t.Errorf("accepted %#v", row)
		}
	}
	if got := pronounce("AWS [[slnc 999]] <i>AI</i> https://example.com/path", 100); got != "エーダブリューエス エーアイ" {
		t.Fatalf("unsafe speech: %q", got)
	}
}
func TestPublisherVerificationAndDeferredSchedule(t *testing.T) {
	publisherURL := "https://github.blog/changelog/2026-12-12-fixture"
	source := object{"id": "github-changelog", "web_url": "https://github.blog/changelog/", "candidates": []any{
		object{"url": publisherURL, "date_kind": "published", "source_datetime": "2026-12-12T10:11:12+09:00"},
	}}
	collection := object{"sources": []any{source}}
	story := object{"primary": object{"url": publisherURL}, "kind": "new", "published": "2026-12-12", "published_zone": "Asia/Tokyo",
		"supporting": []any{object{"url": "https://example.com/unopened"}}}
	followup := object{"primary": object{"url": publisherURL}, "kind": "update", "event_source": object{"url": "https://example.com/unopened"}}
	verified := object{"stories": []any{story, followup}, "web_checked": []any{"other-source"}}
	checked, err := filterVerified(verified, collection, map[string]bool{publisherURL: true}, exclusions, map[string]bool{"github-changelog": true})
	if err != nil {
		t.Fatal(err)
	}
	rows := arr(checked["stories"])
	if len(rows) != 1 || obj(rows[0])["published"] != "2026-12-12T10:11:12+09:00" ||
		len(arr(obj(rows[0])["supporting"])) != 0 || len(arr(checked["web_checked"])) != 1 {
		t.Fatalf("verified: %#v", checked)
	}

	cfg, sources := testConfig(t)
	root := t.TempDir()
	now := time.Date(2026, 12, 12, 8, 30, 0, 0, jst)
	future := dateTime(now.Add(time.Hour))
	state := batchState{Completed: []string{}, Pending: map[string]string{}, RetryAt: &future}
	if err = os.Mkdir(filepath.Join(root, ".work"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = saveBatchState(filepath.Join(root, ".work", "batch-state.json"), state); err != nil {
		t.Fatal(err)
	}
	_, err = generateBatch(root, cfg, sources, now, "05:00", io.Discard)
	var status commandStatus
	if !errors.As(err, &status) || status.code != 0 || !strings.Contains(status.message, "再試行時刻") {
		t.Fatalf("scheduled retry: %v", err)
	}
}
