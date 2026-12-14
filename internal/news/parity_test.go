package news

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func testConfig(t *testing.T) (settings, []source) {
	t.Helper()
	root := filepath.Join("..", "..")
	cfg, err := loadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.Automation.validate(); err != nil {
		t.Fatal(err)
	}
	sources, err := loadSources(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, sources
}
func testFixture(t *testing.T) (object, time.Time) {
	t.Helper()
	var fixture object
	if err := readJSON(filepath.Join("testdata", "python-parity.json"), &fixture); err != nil {
		t.Fatal(err)
	}
	now, err := parseMoment(str(fixture["now"]))
	if err != nil {
		t.Fatal(err)
	}
	return fixture, now.Time.In(jst)
}
func equalJSON(t *testing.T, got, want any) {
	t.Helper()
	if !sameJSON(got, want) {
		left, _ := jsonBytes(got)
		right, _ := jsonBytes(want)
		t.Fatalf("got:\n%s\nwant:\n%s", left, right)
	}
}
func TestPythonParity(t *testing.T) {
	cfg, sources := testConfig(t)
	fixture, now := testFixture(t)
	if cfg.Hours != 24 || cfg.Stories != 12 || len(sources) != 18 {
		t.Fatal("default settings changed")
	}
	responders := obj(fixture["sources"])
	rows := make([]any, 0, len(sources))
	for _, s := range sources {
		t.Run(s.ID, func(t *testing.T) {
			fixture := obj(responders[s.ID])
			requests := arr(fixture["requests"])
			used := 0
			get := func(target *url.URL, kind string) ([]byte, *url.URL, error) {
				t.Helper()
				if used >= len(requests) {
					t.Fatalf("unexpected request for %s", target)
				}
				expected := obj(requests[used])
				used++
				want, err := url.Parse(str(expected["target"]))
				if err != nil {
					t.Fatal(err)
				}
				if kind != str(expected["kind"]) || target.Host != want.Host || target.Scheme != want.Scheme ||
					target.EscapedPath() != want.EscapedPath() || !reflect.DeepEqual(target.Query(), want.Query()) {
					t.Fatalf("request %s %s, want %s %s", kind, target, expected["kind"], want)
				}
				final, err := url.Parse(str(expected["final"]))
				return []byte(str(expected["body"])), final, err
			}
			result := collectSource(s, cfg, now.Add(-24*time.Hour), now, get)
			rows = append(rows, result)
			if used != len(requests) {
				t.Fatalf("requests %d, want %d", used, len(requests))
			}
			equalJSON(t, result, fixture["expected"])
		})
	}
	t.Run("snapshot", func(t *testing.T) {
		result := object{"window_start": dateTime(now.Add(-24 * time.Hour)), "window_end": dateTime(now), "sources": rows}
		got, err := newAttempt(result, sources, cfg, now)
		if err != nil {
			t.Fatal(err)
		}
		equalJSON(t, got, fixture["snapshot"])
		for _, key := range []string{"legacy", "snapshot"} {
			snapshot := obj(fixture[key])
			if _, err = readSnapshot(snapshot, str(snapshot["date"])+".json", now); err != nil {
				t.Errorf("%s: %v", key, err)
			}
		}
	})
	t.Run("report_and_narration", func(t *testing.T) {
		root := t.TempDir()
		data := obj(fixture["report"])
		id := str(obj(fixture["snapshot"])["snapshot_id"])
		report, count, err := createReport(root, obj(data["collection"]), obj(data["verified"]), cfg, now, id)
		if err != nil {
			t.Fatal(err)
		}
		wantCount, _ := integerValue(data["count"])
		if int64(count) != wantCount {
			t.Fatalf("reported %d, want %d", count, wantCount)
		}
		got, err := readText(report)
		if err != nil || string(got) != str(data["expected"]) {
			t.Fatalf("report mismatch: %v\ngot:\n%s\nwant:\n%s", err, got, data["expected"])
		}
		narration, err := saveNarration(root, report)
		if err != nil {
			t.Fatal(err)
		}
		got, err = readText(narration)
		if err != nil || string(got) != str(data["narration"]) {
			t.Fatalf("narration mismatch: %v\n%s", err, got)
		}
		again, count, err := createReport(root, obj(data["collection"]), obj(data["verified"]), cfg, now, "")
		if err != nil || count != 0 {
			t.Fatalf("did not deduplicate: %d, %v", count, err)
		}
		got, err = readText(again)
		if err != nil || string(got) != str(data["deduped"]) {
			t.Fatalf("deduplicated report mismatch: %v\n%s", err, got)
		}
	})
}
func TestHandoffAndSameDayFailures(t *testing.T) {
	cfg, sources := testConfig(t)
	fixture, now := testFixture(t)
	input, output, summary := t.TempDir(), t.TempDir(), t.TempDir()
	attempt := obj(fixture["snapshot"])
	filename := str(attempt["date"]) + ".json"
	writeJSONTest(t, filepath.Join(input, filename), attempt)
	checked, err := readHandoff(input, sources, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, good, err := storeDaily(output, summary, checked, sources, cfg, io.Discard); err != nil || !good {
		t.Fatalf("store: %v, %v", good, err)
	}

	var old object
	readTest(t, filepath.Join(output, filename), &old)
	later := now.Add(30 * time.Minute)
	var rows []any
	for _, s := range sources {
		rows = append(rows, object{"id": s.ID, "status": "failed", "candidates": []any{}, "detail": "名前解決に失敗しました。"})
	}
	failed, err := newAttempt(object{"window_start": dateTime(later.Add(-24 * time.Hour)),
		"window_end": dateTime(later), "sources": rows}, sources, cfg, later)
	if err != nil {
		t.Fatal(err)
	}
	if _, good, err := storeDaily(output, summary, failed, sources, cfg, io.Discard); err != nil || good {
		t.Fatalf("failed store: %v, %v", good, err)
	}
	var result object
	readTest(t, filepath.Join(output, filename), &result)
	equalJSON(t, result["collection"], old["collection"])
	equalJSON(t, result["snapshot_id"], old["snapshot_id"])
	if reason := obj(arr(obj(result["last_attempt"])["sources"])[0])["reason"]; reason != "dns" {
		t.Fatalf("reason = %v", reason)
	}

	private := obj(arr(obj(attempt["collection"])["sources"])[0])
	private["candidates"] = []any{object{"url": "https://news.ycombinator.com/item?id=1&id=2"}}
	id, err := identity(str(attempt["date"]), arr(obj(attempt["collection"])["sources"]), archiveVersion)
	if err != nil {
		t.Fatal(err)
	}
	attempt["snapshot_id"] = id
	writeJSONTest(t, filepath.Join(input, filename), attempt)
	if _, err = readHandoff(input, sources, cfg, later); err == nil {
		t.Fatal("handoff accepted an unapproved route after rehash")
	}
	if err = os.WriteFile(filepath.Join(input, "extra.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = readHandoff(input, sources, cfg, later); err == nil {
		t.Fatal("handoff accepted extra input")
	}
}
func TestPartialMergeKeepsOnlyEligiblePriorEvidence(t *testing.T) {
	cfg, sources := testConfig(t)
	fixture, now := testFixture(t)
	old := obj(obj(fixture["snapshot"])["collection"])
	s := sources[slices.IndexFunc(sources, func(s source) bool { return s.ID == "openai-news" })]
	begin := now.Add(-2 * time.Hour)
	old["sources"] = []any{object{"id": s.ID, "status": "ok", "candidates": []any{
		object{"url": "https://openai.com/index/recent", "source_datetime": dateTime(now.Add(-time.Hour)), "date_kind": "published"},
		object{"url": "https://openai.com/index/old", "source_datetime": dateTime(now.Add(-3 * time.Hour)), "date_kind": "published"},
	}}}
	current := object{"window_start": dateTime(begin), "window_end": dateTime(now), "sources": []any{
		object{"id": s.ID, "status": "failed", "candidates": []any{}},
	}}
	got, err := mergeDay(old, current, sources, cfg)
	if err != nil {
		t.Fatal(err)
	}
	row := obj(arr(got["sources"])[0])
	items := arr(row["candidates"])
	if row["status"] != "partial" || len(items) != 1 || obj(items[0])["url"] != "https://openai.com/index/recent" {
		t.Fatalf("partial result = %#v", row)
	}
}

func TestInputBoundaries(t *testing.T) {
	cfg, sources := testConfig(t)
	t.Run("strict_json", func(t *testing.T) {
		for _, input := range []string{`{"value":1,"value":2}`, `{"value":NaN}`, `{"value":1}{"other":2}`, "{\"a\":\"\xff\"}"} {
			var value object
			if err := decode([]byte(input), &value); err == nil {
				t.Errorf("accepted %q", input)
			}
		}
	})
	t.Run("network_destinations", func(t *testing.T) {
		for _, raw := range []string{"http://example.com", "https://127.0.0.1/", "https://alice@example.com/", "https://example.com:444/", "https://note.qiita.com/"} {
			if _, err := safeURL(raw, cfg.Excluded, nil); err == nil {
				t.Errorf("accepted %s", raw)
			}
		}
		for _, raw := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::ffff:10.0.0.1", "2001:db8::1", "192.0.2.5", "100.64.0.1", "224.0.0.1"} {
			if publicIP(netip.MustParseAddr(raw)) {
				t.Errorf("accepted %s", raw)
			}
		}
		for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
			if !publicIP(netip.MustParseAddr(raw)) {
				t.Errorf("rejected %s", raw)
			}
		}
	})
	t.Run("public_archive", func(t *testing.T) {
		s := sources[slices.IndexFunc(sources, func(s source) bool { return s.ID == "openai-news" })]
		for _, raw := range []string{"https://openai.com/private/notes", "https://openai.com/index/preview-sample", "https://openai.com/index/file%252Ftoken", "https://openai.com/index/8e4d15ad-a478-46c7-96b8-dda771661008"} {
			if _, err := publicURL(raw, cfg, s); err == nil {
				t.Errorf("accepted %s", raw)
			}
		}
		address, err := publicURL("https://openai.com/research/public-report/?token=fixture#part", cfg, s)
		if err != nil || address != "https://openai.com/research/public-report" {
			t.Fatalf("publicURL = %s, %v", address, err)
		}
		s = sources[slices.IndexFunc(sources, func(s source) bool { return s.ID == "jvn" })]
		if address, err = publicURL("https://jvn.jp/jp/JVN%2308613919/index.html", cfg, s); err != nil || address != "https://jvn.jp/jp/JVN08613919/index.html" {
			t.Fatalf("JVN = %s, %v", address, err)
		}
	})
	t.Run("xml_declarations", func(t *testing.T) {
		m, err := parseMoment("2026-12-12T06:00:00Z")
		if err != nil {
			t.Fatal(err)
		}
		s := sources[slices.IndexFunc(sources, func(s source) bool { return s.Method == "feed" })]
		for _, fragment := range []string{`<!DOCTYPE rss SYSTEM "fixture"><rss/>`, `<!ENTITY x "fixture"><rss/>`, "<rss>\x00</rss>", "<broken>"} {
			get := func(target *url.URL, _ string) ([]byte, *url.URL, error) { return []byte(fragment), target, nil }
			if _, err = feedRows(get, s, cfg, m.Add(-time.Hour), m.Time); err == nil {
				t.Errorf("accepted %q", fragment)
			}
		}
	})
	t.Run("filesystem", func(t *testing.T) {
		root := t.TempDir()
		real := filepath.Join(root, "real")
		if err := os.WriteFile(real, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "2026-12-12_083000.md")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := directFile(root, filepath.Base(link), reportPattern); err == nil {
			t.Fatal("followed a report symlink")
		}
		if err := atomicWrite(link, []byte("modified"), true); err == nil {
			t.Fatal("replaced a symlink")
		}
		if _, err := lock(link, false); err == nil {
			t.Fatal("lock followed a symlink")
		}
		if data, _ := os.ReadFile(real); string(data) != "original" {
			t.Fatal("modified symlink target")
		}
	})
}

func TestReportWindowsAndCLI(t *testing.T) {
	_, now := testFixture(t)
	start := now.Add(-24 * time.Hour)
	for _, row := range []struct {
		raw, want string
		zone      *time.Location
	}{
		{"2026-12-11T09:30:00Z", "inside", nil},
		{"2026-12-11T09:29:59.999Z", "outside", nil},
		{"2026-12-12T09:30:00.001Z", "outside", nil},
		{"2026-12-12", "boundary", jst}, {"2026-12-10", "outside", jst}, {"2026-12-11", "boundary", jst}, {"2026-12-15", "outside", nil},
	} {
		t.Run(row.raw, func(t *testing.T) {
			m, err := parseMoment(row.raw)
			if err != nil {
				t.Fatal(err)
			}
			if state := m.window(start, now, row.zone); state != row.want {
				t.Errorf("got %s, want %s", state, row.want)
			}
		})
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "reports"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-12-11_210000.md", "2026-12-12_060000.md", "2026-12-12_150000_001.md"} {
		if err := os.WriteFile(filepath.Join(root, "reports", name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct{ target, want string }{
		{"", "2026-12-12_150000_001.md"}, {"2026-12-12", "2026-12-12_150000_001.md"}, {"reports/2026-12-12_060000.md", "2026-12-12_060000.md"},
		{"2026-02-30", ""}, {"../2026-12-12_060000.md", ""}, {"2026-12-13", ""},
	} {
		t.Run(test.target, func(t *testing.T) {
			var out bytes.Buffer
			err := (invocation{target: test.target}).view(root, &out)
			if test.want == "" && err == nil {
				t.Fatal("expected a view error")
			}
			if out.String() != test.want {
				t.Fatalf("view wrote %q, error %v", out.String(), err)
			}
		})
	}
	call, err := parseInvocation([]string{"read", "reports/2026-12-12_060000.md", "--script-only"}, io.Discard, io.Discard)
	if err != nil || call.target != "reports/2026-12-12_060000.md" || !call.script {
		t.Fatalf("read parse = %#v, %v", call, err)
	}
	for _, args := range [][]string{
		{"read", "--script-only", "--save-audio"}, {"read", "--latest-narration", "name.txt"}, {"report", "--collection", "a.json"}, {"launch-agent", "--hour", "5"},
	} {
		if _, err = parseInvocation(args, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
func TestCodexEvidenceAndErrors(t *testing.T) {
	open := `{"type":"item.completed","item":{"type":"web_search","action":{"type":"open_page","url":"https://example.com/release?utm_source=test"}}}`
	done := `{"type":"turn.completed"}`
	for _, tc := range []struct {
		name, out, errout string
		runErr            error
		status            int
	}{
		{"opened", open + "\n" + done, "", nil, 0},
		{"search_only", strings.ReplaceAll(open, "open_page", "search") + "\n" + done, "", nil, 1},
		{"prohibited_tool", open + "\n" + `{"type":"item.completed","item":{"type":"command_execution"}}` + "\n" + done, "", nil, 1},
		{"auth", "", "token expired", errors.New("exit 1"), 10},
		{"quota", "", "rate-limit", errors.New("exit 1"), 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence, err := checkCodexRun(tc.out, tc.errout, tc.runErr, exclusions)
			if tc.status == 0 {
				if err != nil || !evidence["https://example.com/release"] {
					t.Fatalf("evidence = %v, %v", evidence, err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted invalid run")
			}
			var status commandStatus
			if tc.status != 1 && (!errors.As(err, &status) || status.code != tc.status) {
				t.Fatalf("status %v", err)
			}
		})
	}
}
func readTest(t *testing.T, path string, target any) {
	t.Helper()
	if err := readJSON(path, target); err != nil {
		t.Fatal(err)
	}
}
func writeJSONTest(t *testing.T, path string, value any) {
	t.Helper()
	data, err := jsonBytes(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
