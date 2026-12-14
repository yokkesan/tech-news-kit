package news

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditorSharesReportsAndRejectsStaleEdits(t *testing.T) {
	root := t.TempDir()
	name := "2026-12-12_080000.md"
	path := filepath.Join(root, "reports", name)
	if err := os.Mkdir(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	batch := "<!-- tech-news-batch v1: " + strings.Repeat("a", 64) + " -->"
	history := "<!-- tech-news-history v1:  -->"
	original := []byte("# First\n\n" + batch + "\n" + history + "\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8787"
	const origin = "http://" + host
	app := editor{root: root, origin: origin, token: "fixture-token", log: io.Discard}
	handler := app.handler(host, root)
	send := func(method, host, pageOrigin, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, origin+"/api/reports/"+name, strings.NewReader(body))
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Origin", pageOrigin)
		r.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, r)
		return result
	}
	for _, result := range []*httptest.ResponseRecorder{
		send(http.MethodGet, "example.com", "", app.token, ""),
		send(http.MethodGet, host, "", "", ""),
		send(http.MethodPut, host, "http://example.com", app.token, "{}"),
	} {
		if result.Code != http.StatusForbidden {
			t.Fatalf("cross-origin or unauthenticated access: %d", result.Code)
		}
	}
	result := send(http.MethodGet, host, "", app.token, "")
	if result.Code != http.StatusOK || strings.Contains(result.Body.String(), "tech-news-batch") {
		t.Fatalf("report view: %d %s", result.Code, result.Body)
	}
	input, err := jsonBytes(object{"markdown": "# Edited\n", "revision": sha(original)})
	if err != nil {
		t.Fatal(err)
	}
	result = send(http.MethodPut, host, origin, app.token, string(input))
	if result.Code != http.StatusOK {
		t.Fatalf("save: %d %s", result.Code, result.Body)
	}
	result = send(http.MethodPut, host, origin, app.token, string(input))
	if result.Code != http.StatusConflict {
		t.Fatalf("stale edit: %d %s", result.Code, result.Body)
	}
	var output bytes.Buffer
	if err := (invocation{target: name}).view(root, &output); err != nil {
		t.Fatal(err)
	}
	want := "# Edited\n\n" + editedReportMarker + "\n" + batch + "\n" + history + "\n"
	if output.String() != want {
		t.Fatalf("CLI view: %q", output.String())
	}
	_, script, err := readScript(root, name, false)
	if err != nil || script != "Edited\n" {
		t.Fatalf("edited report speech: %q %v", script, err)
	}
}

func TestReportSubmissionKeepsIndexAndRejectsForeignChanges(t *testing.T) {
	project, remote := t.TempDir(), t.TempDir()
	t.Setenv("GIT_AUTHOR_NAME", "Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "fixture@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "fixture@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitTest(t, remote, "init", "--bare", "-b", "main")
	gitTest(t, project, "init", "-b", "main")
	gitTest(t, project, "commit", "--allow-empty", "-m", "Initial main")
	gitTest(t, project, "remote", "add", "origin", remote)
	gitTest(t, project, "push", "origin", "main")
	main := gitTest(t, project, "rev-parse", "HEAD")
	gitTest(t, project, "switch", "-c", "local-work")
	if err := os.Mkdir(filepath.Join(project, "reports"), 0755); err != nil {
		t.Fatal(err)
	}
	name := "2026-12-12_080000.md"
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("local.txt", "keep staged")
	gitTest(t, project, "add", "local.txt")
	write("reports/"+name, "# First\n")
	cfg := automation{Remote: "origin", Branch: "daily-news-data", GitTimeout: 5}
	send := func() {
		t.Helper()
		if err := publishReport(project, cfg, name, "", io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	send()
	write("reports/"+name, "# Second\n")
	send()
	if remoteMain := gitTest(t, remote, "rev-parse", "main"); remoteMain != main {
		t.Fatalf("submission updated main: %s", remoteMain)
	}
	if actual := gitTest(t, project, "symbolic-ref", "--short", "HEAD"); actual != "local-work" {
		t.Fatalf("local branch was switched: %s", actual)
	}
	if staged := gitTest(t, project, "diff", "--cached", "--name-only"); staged != "local.txt" {
		t.Fatalf("index changed: %s", staged)
	}
	queue := gitTest(t, remote, "rev-parse", reportBranch)
	if err := validateReportMerge(remote, main, queue); err != nil {
		t.Fatal(err)
	}
	if content := gitTest(t, remote, "show", queue+":reports/"+name); content != "# Second" {
		t.Fatalf("submission content: %q", content)
	}
	gitTest(t, project, "commit", "-m", "Unrelated change")
	foreign := gitTest(t, project, "rev-parse", "HEAD")
	if err := validateReportMerge(project, main, foreign); err == nil {
		t.Fatal("merge accepted a non-report change")
	}
}
