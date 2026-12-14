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
	root, remote := executionFixture(t)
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
	gitTest(t, root, "add", "reports/"+name)
	gitTest(t, root, "commit", "-m", "Report fixture")
	gitTest(t, root, "push", "origin", reportBranch)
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
	if pushed := gitTest(t, remote, "show", reportBranch+":reports/"+name); !strings.HasPrefix(pushed, "# Edited") {
		t.Fatalf("editor did not push the saved version: %q", pushed)
	}
	want := "# Edited\n\n" + editedReportMarker + "\n" + batch + "\n" + history + "\n"
	if output.String() != want {
		t.Fatalf("CLI view: %q", output.String())
	}
	_, script, err := readScript(root, name, false)
	if err != nil || script != "Edited\n" {
		t.Fatalf("edited report speech: %q %v", script, err)
	}
	gitTest(t, root, "switch", "main")
	if result := send(http.MethodGet, host, "", app.token, ""); result.Code != http.StatusConflict {
		t.Fatalf("an open editor remained active after switching branches: %d", result.Code)
	}

}
