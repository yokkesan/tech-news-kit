package news

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCollectionSaveRetriesWhenReportAdvancesExecutionBranch(t *testing.T) {
	project, remote := executionFixture(t)
	gitTest(t, project, "switch", "main")
	copyFixtureFile(t, project, "config/sources.json")
	cfg, err := loadSettings(project)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := loadSources(project, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sources = enabledSources(sources)
	now := time.Now().In(jst).Truncate(time.Microsecond).Add(-time.Minute)
	input := t.TempDir()
	name := now.Format("2006-01-02") + ".json"
	rows := []any{}
	for _, source := range sources {
		rows = append(rows, object{"id": source.ID, "status": "ok", "candidates": []any{}})
	}
	attempt, err := newAttempt(object{"sources": rows, "window_start": dateTime(now.Add(-24 * time.Hour)), "window_end": dateTime(now)}, sources, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	writeJSONTest(t, filepath.Join(input, name), attempt)

	writer := filepath.Join(t.TempDir(), "writer")
	gitTest(t, project, "clone", "--branch", reportBranch, remote, writer)
	const report = "reports/2026-12-12_080000.md"
	writeExecutionFile(t, writer, report, "# Saved while collection is pushed\n")
	gitTest(t, writer, "add", report)
	gitTest(t, writer, "commit", "-m", "Save a report")
	t.Setenv("TEST_COLLECTION_WRITER", writer)
	t.Setenv("TEST_COLLECTION_RACE_MARKER", filepath.Join(t.TempDir(), "race"))
	t.Setenv("DEFAULT_BRANCH", "main")
	t.Setenv("SUMMARY_AUTHOR_NAME", "Fixture")
	t.Setenv("SUMMARY_AUTHOR_EMAIL", "fixture@example.com")
	hook := filepath.Join(project, ".git", "hooks", "pre-push")
	writeExecutionFile(t, project, ".git/hooks/pre-push", `#!/bin/sh
set -eu
if [ ! -e "$TEST_COLLECTION_RACE_MARKER" ]; then
  touch "$TEST_COLLECTION_RACE_MARKER"
  git -C "$TEST_COLLECTION_WRITER" push origin HEAD:refs/heads/report-submissions
fi
`)
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	cli := workflowCLI(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "save-collected-news.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		cmd := exec.Command("bash", script, cli, input)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("collection save: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := run(); !strings.Contains(out, "A branch advanced while saving collection results") {
		t.Fatalf("expected an actual retry after concurrent push:\n%s", out)
	}
	if files := gitTest(t, remote, "ls-tree", "-r", "--name-only", reportBranch, "--", "data", "reports"); files != "data/"+name+"\n"+report {
		t.Fatalf("collection or concurrent report was lost: %q", files)
	}
	if data := gitTest(t, remote, "ls-tree", "-r", "--name-only", "main", "--", "data", "reports", "summaries"); data != "summaries/"+name {
		t.Fatalf("main should contain only the summary: %q", data)
	}
	head := gitTest(t, remote, "rev-parse", reportBranch)
	if out := run(); !strings.Contains(out, "The collection results are unchanged") {
		t.Fatalf("rerunning the same artifact changed the data: %s", out)
	}
	if after := gitTest(t, remote, "rev-parse", reportBranch); head != after {
		t.Fatalf("rerunning the same artifact created a commit: %s", after)
	}
}

func TestReportPushRetriesWhenCollectionAdvancesExecutionBranch(t *testing.T) {
	project, remote := executionFixture(t)
	writer := filepath.Join(t.TempDir(), "collector")
	gitTest(t, project, "clone", "--branch", reportBranch, remote, writer)
	const data = "data/2026-12-12.json"
	writeExecutionFile(t, writer, data, "{}\n")
	gitTest(t, writer, "add", data)
	gitTest(t, writer, "commit", "-m", "Save daily data")
	gitTest(t, writer, "push", "origin", reportBranch)
	fixture, now := testFixture(t)
	report := obj(fixture["report"])
	if err := os.Mkdir(filepath.Join(project, ".work"), 0755); err != nil {
		t.Fatal(err)
	}
	writeJSONTest(t, filepath.Join(project, ".work", "collection.json"), obj(report["collection"]))
	writeJSONTest(t, filepath.Join(project, ".work", "verified.json"), obj(report["verified"]))
	call := invocation{command: "report", collection: "collection.json", verified: "verified.json"}
	if err := call.run(project, now, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	files := gitTest(t, remote, "ls-tree", "-r", "--name-only", reportBranch, "--", "data", "reports")
	if !strings.HasPrefix(files, data+"\nreports/") {
		t.Fatalf("the shared branch did not receive both changes: %q", files)
	}
}
