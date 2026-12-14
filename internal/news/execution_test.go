package news

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func executionFixture(t *testing.T) (string, string) {
	t.Helper()
	project, remote := t.TempDir(), t.TempDir()
	t.Setenv("GIT_AUTHOR_NAME", "Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "fixture@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "fixture@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitTest(t, remote, "init", "--bare", "-b", "main")
	gitTest(t, project, "init", "-b", "main")
	copyFixtureFile(t, project, "config/settings.json")
	gitTest(t, project, "add", "config/settings.json")
	gitTest(t, project, "commit", "-m", "Initial main")
	gitTest(t, project, "remote", "add", "origin", remote)
	gitTest(t, project, "push", "origin", "main")
	gitTest(t, project, "switch", "-c", reportBranch)
	gitTest(t, project, "push", "origin", reportBranch)
	return project, remote
}

func writeExecutionFile(t *testing.T, root, path, content string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionBranchGateLeavesWorkflowCommandsAvailable(t *testing.T) {
	project, _ := executionFixture(t)
	if err := executionBranch(project); err != nil {
		t.Fatal(err)
	}
	if err := executionBranch(filepath.Join(project, "config")); !errors.Is(err, errExecutionBranch) {
		t.Fatalf("subdirectory accepted: %v", err)
	}
	for _, branch := range []string{"main", "HEAD~0"} {
		if branch == "main" {
			gitTest(t, project, "switch", branch)
		} else {
			gitTest(t, project, "switch", "--detach", branch)
		}
		for _, command := range []string{"web", "report", "generate-batch", "collect", "view", "read", "stop", "sync"} {
			if err := (invocation{command: command}).run(project, time.Now(), io.Discard, io.Discard); !errors.Is(err, errExecutionBranch) {
				t.Fatalf("%s accepted on %s: %v", command, branch, err)
			}
		}
		var output bytes.Buffer
		if err := (invocation{command: "data-branch"}).run(project, time.Now(), &output, io.Discard); err != nil ||
			output.String() != reportBranch+"\n" {
			t.Fatalf("workflow command on %s: %q %v", branch, output.String(), err)
		}
	}
}

func TestManualReportCLICommitsOnceForTheSameInputs(t *testing.T) {
	project, remote := executionFixture(t)
	fixture, now := testFixture(t)
	report := obj(fixture["report"])
	if err := os.Mkdir(filepath.Join(project, ".work"), 0755); err != nil {
		t.Fatal(err)
	}
	writeJSONTest(t, filepath.Join(project, ".work", "collection.json"), obj(report["collection"]))
	writeJSONTest(t, filepath.Join(project, ".work", "verified.json"), obj(report["verified"]))
	call := invocation{command: "report", collection: "collection.json", verified: "verified.json"}
	var output bytes.Buffer
	if err := call.run(project, now, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	head := gitTest(t, remote, "rev-parse", reportBranch)
	if files := gitTest(t, remote, "show", "--format=", "--name-only", head); !strings.HasPrefix(files, "reports/") {
		t.Fatalf("manual report was not committed: %q", files)
	}
	output.Reset()
	if err := call.run(project, now.Add(time.Second), &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if current := gitTest(t, remote, "rev-parse", reportBranch); current != head || !strings.Contains(output.String(), "同じ入力") {
		t.Fatalf("a retry created a different report: %s %q", current, output.String())
	}
}

func TestReportAutocommitPushFailureAndSync(t *testing.T) {
	project, remote := executionFixture(t)
	cfg, err := loadSettings(project)
	if err != nil {
		t.Fatal(err)
	}
	const name = "2026-12-12_080000.md"
	path := "reports/" + name
	writeExecutionFile(t, project, "unrelated.txt", "keep staged")
	gitTest(t, project, "add", "unrelated.txt")
	record := func(root, markdown string) error {
		return withReportChanges(root, cfg.Automation, false, func(queue func(string) error) error {
			writeExecutionFile(t, root, path, markdown+"\n")
			return queue(name)
		})
	}
	if err := record(project, "# Original"); err != nil {
		t.Fatal(err)
	}
	if staged := gitTest(t, project, "diff", "--cached", "--name-only"); staged != "unrelated.txt" {
		t.Fatalf("index changed: %s", staged)
	}
	if files := gitTest(t, project, "show", "--format=", "--name-only", "HEAD"); files != path {
		t.Fatalf("auto-commit included other files: %s", files)
	}
	client := filepath.Join(t.TempDir(), "second")
	gitTest(t, project, "clone", "--branch", reportBranch, remote, client)
	if err := record(project, "# First writer"); err != nil {
		t.Fatal(err)
	}
	if err := record(client, "# Second writer"); !errors.Is(err, errReportPush) {
		t.Fatalf("expected non-fast-forward rejection: %v", err)
	}
	if text := gitTest(t, client, "show", "HEAD:"+path); text != "# Second writer" {
		t.Fatalf("failed push lost the local commit: %q", text)
	}
	if err := withReportChanges(client, cfg.Automation, true, nil); err == nil {
		t.Fatal("sync accepted concurrent changes to the same line")
	}
	if text := gitTest(t, remote, "show", reportBranch+":"+path); text != "# First writer" {
		t.Fatalf("conflict changed the remote report: %q", text)
	}
	writeExecutionFile(t, client, path, "# Resolved report\n")
	gitTest(t, client, "add", path)
	gitTest(t, client, "commit", "-m", "Resolve report conflict")
	mainClient := filepath.Join(t.TempDir(), "main")
	gitTest(t, project, "clone", "--branch", "main", remote, mainClient)
	writeExecutionFile(t, mainClient, "runtime.go", "package fixture\n")
	gitTest(t, mainClient, "add", "runtime.go")
	gitTest(t, mainClient, "commit", "-m", "Update runtime code")
	gitTest(t, mainClient, "push", "origin", "main")
	if err := withReportChanges(client, cfg.Automation, true, nil); err != nil {
		t.Fatal(err)
	}
	if text := gitTest(t, remote, "show", reportBranch+":"+path); text != "# Resolved report" {
		t.Fatalf("sync did not retry the local report: %q", text)
	}
	if text := gitTest(t, remote, "show", reportBranch+":runtime.go"); text != "package fixture" {
		t.Fatalf("main code was not synchronized: %q", text)
	}
	if files := gitTest(t, remote, "ls-tree", "-r", "--name-only", "main", "--", "reports"); files != "" {
		t.Fatalf("automatic push updated main: %s", files)
	}
}

func TestNightlyMergeAppliesOnlyReportsAndRetainsMainOnConflict(t *testing.T) {
	project, remote := executionFixture(t)
	cfg, err := loadSettings(project)
	if err != nil {
		t.Fatal(err)
	}
	const name = "2026-12-12_080000.md"
	path := "reports/" + name
	save := func(content string) {
		t.Helper()
		if err := withReportChanges(project, cfg.Automation, false, func(queue func(string) error) error {
			writeExecutionFile(t, project, path, content+"\n")
			return queue(name)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Changes committed by hand on the execution branch should remain there.
	writeExecutionFile(t, project, "local.go", "package private\n")
	writeExecutionFile(t, project, "config/settings.json", "{}\n")
	writeExecutionFile(t, project, "data/2026-12-12.json", "{}\n")
	gitTest(t, project, "add", "local.go", "config/settings.json", "data/2026-12-12.json")
	executionCode := gitTest(t, project, "commit", "-m", "Execution-only code and settings")
	if executionCode == "" {
		t.Fatal("fixture commit not created")
	}
	save("# Original")

	runner := filepath.Join(t.TempDir(), "runner")
	gitTest(t, project, "clone", "--branch", "main", remote, runner)
	fixtureCLI := workflowCLI(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "merge-reports.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func() (string, error) {
		cmd := exec.Command("bash", script, fixtureCLI)
		cmd.Dir = runner
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	assertNight := func() {
		t.Helper()
		if output, err := run(); err != nil {
			t.Fatalf("nightly workflow: %v %s", err, output)
		}
	}
	assertNight()
	if paths := gitTest(t, remote, "ls-tree", "-r", "--name-only", "main"); paths != "config/settings.json\n"+path {
		t.Fatalf("main includes execution-only paths: %q", paths)
	}
	if content := gitTest(t, remote, "show", "main:config/settings.json"); content == "{}" {
		t.Fatal("main settings were overwritten")
	}
	if log := gitTest(t, remote, "log", "--format=%s", "main"); strings.Contains(log, "Execution-only code and settings") {
		t.Fatalf("execution commit was included in main history: %q", log)
	}
	firstImport := gitTest(t, remote, "rev-parse", "main")
	assertNight()
	if current := gitTest(t, remote, "rev-parse", "main"); current != firstImport {
		t.Fatal("an unchanged rerun updated main")
	}

	save("# Update without a code sync")
	assertNight()
	if err := withReportChanges(project, cfg.Automation, true, nil); err != nil {
		t.Fatal(err)
	}
	save("# Update after a code sync")
	assertNight()

	writeExecutionFile(t, runner, path, "# Different main edit\n")
	gitTest(t, runner, "add", path)
	gitTest(t, runner, "commit", "-m", "Edit report on main")
	gitTest(t, runner, "push", "origin", "main")
	before := gitTest(t, remote, "rev-parse", "main")
	save("# Different execution edit")
	if output, err := run(); err == nil || !strings.Contains(output, "Report merge failed") {
		t.Fatalf("expected a conflict: %v %s", err, output)
	}
	if after := gitTest(t, remote, "rev-parse", "main"); after != before {
		t.Fatalf("failed workflow changed main: %s to %s", before, after)
	}
	if status := gitTest(t, runner, "status", "--porcelain"); status != "" {
		t.Fatalf("workflow left a partial merge: %q", status)
	}
}

func workflowCLI(t *testing.T) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_TECH_NEWS_BINARY", bin)
	dir := t.TempDir()
	cli := filepath.Join(dir, "fixture-cli")
	writeExecutionFile(t, dir, "fixture-cli",
		"#!/bin/sh\nexec \"$TEST_TECH_NEWS_BINARY\" -test.run '^TestWorkflowCLIHelper$' -- \"$@\"\n")
	if err := os.Chmod(cli, 0700); err != nil {
		t.Fatal(err)
	}
	return cli
}

// The shell integration tests invoke the actual Go CLI in each checkout.
func TestWorkflowCLIHelper(t *testing.T) {
	for index, arg := range os.Args {
		if arg == "--" && os.Getenv("TEST_TECH_NEWS_BINARY") != "" {
			os.Exit(Run(os.Args[index+1:], os.Stdout, os.Stderr))
		}
	}
}
