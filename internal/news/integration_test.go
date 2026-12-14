package news

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func copyFixtureFile(t *testing.T, root, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name)
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func gitTest(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.com",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.com", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, output, err)
	}
	return strings.TrimSpace(string(output))
}
func TestGitCodexReportRecovery(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is needed for the isolated integration test")
	}
	project, origin := t.TempDir(), t.TempDir()
	for _, name := range []string{"config/settings.json", "config/sources.json", "config/verified-schema.json",
		".agents/skills/tech-news-report/references/verified-input.md"} {
		copyFixtureFile(t, project, name)
	}
	cfg, err := loadSettings(project)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := loadSources(project, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fixture, now := testFixture(t)
	attempt := obj(fixture["snapshot"])
	id := str(attempt["snapshot_id"])
	if err = os.Mkdir(filepath.Join(origin, "data"), 0755); err != nil {
		t.Fatal(err)
	}
	writeJSONTest(t, filepath.Join(origin, "data", str(attempt["date"])+".json"), attempt)
	gitTest(t, origin, "init", "-b", cfg.Automation.Branch)
	gitTest(t, origin, "add", "data")
	gitTest(t, origin, "commit", "-m", "Fixture snapshot")
	gitTest(t, project, "init", "-b", "main")
	gitTest(t, project, "remote", "add", cfg.Automation.Remote, origin)

	bin := t.TempDir()
	fake := filepath.Join(bin, "codex")
	program := `#!/bin/sh
set -eu
if [ "${1:-}" = login ]; then
  printf '%s\n' 'Logged in using ChatGPT'
  exit 0
fi
test -z "${OPENAI_API_KEY:-}"
test ! -d .git
case "$*" in
  *--ask-for-approval\ never*--sandbox\ read-only*--ignore-user-config*--ephemeral*--json*--output-schema*--disable\ shell_tool*) ;;
  *) exit 25 ;;
esac
if [ -f "${0%/*}/quota" ]; then
  printf '%s\n' 'usage limit' >&2
  exit 1
fi
out=
while [ "$#" -gt 0 ]; do
  if [ "$1" = -o ]; then shift; out="$1"; fi
  shift
done
test -n "$out"
/bin/cat > /dev/null
/bin/cat "${0%/*}/verified.json" > "$out"
printf '%s\n' '{"type":"item.completed","item":{"type":"web_search","action":{"type":"open_page","url":"https://example.com/releases/new"}}}'
printf '%s\n' '{"type":"turn.completed"}'
printf 'verified\n' >> "${0%/*}/calls"
`
	if err = os.WriteFile(fake, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	output := obj(obj(fixture["report"])["verified"])
	output["stories"] = arr(output["stories"])[:1]
	writeJSONTest(t, filepath.Join(bin, "verified.json"), output)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OPENAI_API_KEY", "fixture-must-not-be-forwarded")
	first, err := generateBatch(project, cfg, sources, now, "", io.Discard)
	if err != nil || !first.created {
		t.Fatalf("initial batch: %+v %v", first, err)
	}
	if !strings.Contains(first.report, filepath.Join(project, "reports")) {
		t.Fatalf("unexpected report path: %v", first.report)
	}
	found, err := publishedBatches(project)
	if err != nil || found[id] != first.report {
		t.Fatalf("batch footer: %v %v", found, err)
	}
	if err = os.Remove(first.narration); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		again, err := generateBatch(project, cfg, sources, now, "", io.Discard)
		if err != nil || again.created || again.report != first.report || again.narration != first.narration {
			t.Fatalf("batch recovery: %+v %v", again, err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(bin, "calls"))
	if err != nil || string(calls) != "verified\n" {
		t.Fatalf("expected one Codex verification, got %q (%v)", calls, err)
	}
	if branch := gitTest(t, project, "symbolic-ref", "--short", "HEAD"); branch != "main" {
		t.Fatalf("changed current branch to %s", branch)
	}
	if _, err = os.Stat(filepath.Join(project, "data")); !os.IsNotExist(err) {
		t.Fatalf("unexpected checked-out data: %v", err)
	}

	t.Run("quota_retains_pending_data", func(t *testing.T) {
		project := t.TempDir()
		for _, name := range []string{"config/verified-schema.json", ".agents/skills/tech-news-report/references/verified-input.md"} {
			copyFixtureFile(t, project, name)
		}
		gitTest(t, project, "init", "-b", "main")
		gitTest(t, project, "remote", "add", cfg.Automation.Remote, origin)
		if err := os.WriteFile(filepath.Join(bin, "quota"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := generateBatch(project, cfg, sources, now, "", io.Discard)
		var status commandStatus
		if !errors.As(err, &status) || status.code != 11 {
			t.Fatalf("status: %v", err)
		}
		state, err := loadBatchState(filepath.Join(project, ".work", "batch-state.json"))
		if err != nil || len(state.Completed) != 0 || state.RetryAt == nil {
			t.Fatalf("state: %+v %v", state, err)
		}
		retry, err := parseMoment(*state.RetryAt)
		if err != nil || retry.Sub(now) < time.Duration(cfg.Automation.LimitDelay)*time.Minute {
			t.Fatalf("retry: %v %v", retry, err)
		}
	})
}

func TestConcurrentPublish(t *testing.T) {
	cfg, _ := testConfig(t)
	fixture, now := testFixture(t)
	input := obj(fixture["report"])
	root := t.TempDir()
	counts := make(chan int, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			_, count, err := createReport(root, obj(input["collection"]), obj(input["verified"]), cfg, now, "")
			if err != nil {
				t.Error(err)
			}
			counts <- count
		})
	}
	workers.Wait()
	close(counts)
	total := 0
	for count := range counts {
		total += count
	}
	want, _ := integerValue(input["count"])
	if int64(total) != want {
		t.Fatalf("published %d stories across both reports, want %d", total, want)
	}
}

func TestPlaybackAndAudioBoundaries(t *testing.T) {
	t.Run("reject_untrusted_state_dir", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".work"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(root, ".work", "playback")); err != nil {
			t.Fatal(err)
		}
		if _, err := stopPlayback(root); err == nil {
			t.Fatal("followed playback state symlink")
		}
	})
	t.Run("exclusive_lease_and_cancellation", func(t *testing.T) {
		root := t.TempDir()
		path, err := playbackDir(root)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := lock(filepath.Join(path, "active.lock"), true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lease.Close() })
		if err = startPlayback(root, "fixture", "Kyoko", 180); err == nil {
			t.Fatal("started overlapping playback")
		}
		done := make(chan error, 1)
		go func() {
			played, err := playChild("/bin/sleep", []string{"15"}, filepath.Join(path, "stop"), lease, nil)
			_ = lease.Close()
			if played {
				err = errors.New("worker completed instead of cancelling")
			}
			done <- err
		}()
		stopped, err := stopPlayback(root)
		if err != nil || !stopped {
			t.Fatalf("stop: %v %v", stopped, err)
		}
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		if active, err := playbackActive(path); err != nil || active {
			t.Fatalf("lease after stop: %v %v", active, err)
		}
	})
	t.Run("aiff_frames_and_truncation", func(t *testing.T) {
		var sound bytes.Buffer
		sound.WriteString("FORM")
		sound.Write(make([]byte, 4))
		sound.WriteString("AIFFCOMM")
		_ = binary.Write(&sound, binary.BigEndian, uint32(18))
		sound.Write([]byte{0, 1})
		_ = binary.Write(&sound, binary.BigEndian, uint32(1))
		sound.Write(make([]byte, 12))
		sound.WriteString("SSND")
		_ = binary.Write(&sound, binary.BigEndian, uint32(10))
		sound.Write(make([]byte, 10))
		payload := sound.Bytes()
		binary.BigEndian.PutUint32(payload[4:8], uint32(len(payload)-8))
		file := filepath.Join(t.TempDir(), "fixture.aiff")
		if err := os.WriteFile(file, payload, 0600); err != nil {
			t.Fatal(err)
		}
		if !validAudio(file) {
			t.Fatal("valid AIFF rejected")
		}
		if err := os.WriteFile(file, payload[:len(payload)-1], 0600); err != nil {
			t.Fatal(err)
		}
		if validAudio(file) {
			t.Fatal("truncated AIFF accepted")
		}
	})
}
func TestLaunchAgentPlist(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := filepath.Join(t.TempDir(), "a & b")
	data, err := launchAgent(root, 5, 0, automation{Delay: 30})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"local.tech-news-kit.generate", "generate-batch", "05:00", "<integer>1800</integer>", "<integer>5</integer>", "a &amp; b", "news-batch.err.log"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("plist is missing %q", want)
		}
	}
	if runtime.GOOS == "darwin" {
		path := filepath.Join(t.TempDir(), "fixture.plist")
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
			t.Fatalf("plutil: %v %s", err, output)
		}
	}
}
