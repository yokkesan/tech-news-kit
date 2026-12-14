package news

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const reportBranch = "report-submissions"

type reportGit struct {
	root    string
	timeout time.Duration
}

func (g reportGit) run(input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	output := limitedOutput{limit: maxInput}
	cmd.Stdout = &output
	err := cmd.Run()
	return output.Bytes(), err
}

func validateReportMerge(root, base, tree string, reportsOnly bool) error {
	g := reportGit{root: root, timeout: time.Minute}
	args := []string{"diff", "--raw", "--no-abbrev", "--no-renames", "-z", base, tree, "--"}
	if reportsOnly {
		args = append(args, "reports")
	}
	changes, err := g.run(nil, args...)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	// Git emits a metadata record and a pathname for every change.
	fields := strings.Split(strings.TrimSuffix(string(changes), "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return errors.New("レポート差分の形式を確認できません。")
	}
	for i := 0; i < len(fields); i += 2 {
		meta, path := strings.Fields(fields[i]), fields[i+1]
		name, ok := strings.CutPrefix(path, "reports/")
		if len(meta) != 5 || meta[1] != "100644" || (meta[4] != "A" && meta[4] != "M") ||
			!ok || !validReportName(name) {
			return fmt.Errorf("レポートの追加・更新以外の変更を検出しました (%q)。", path)
		}
		data, err := g.run(nil, "cat-file", "blob", meta[3])
		if err != nil || !validMarkdown(data) {
			return fmt.Errorf("レポートのMarkdown形式またはサイズが無効です (%q)。", path)
		}
		_, footer := splitReport(string(data))
		footer = strings.TrimPrefix(footer, editedReportMarker+"\n")
		footer = strings.TrimPrefix(footer, editedReportMarker+"\r\n")
		batch, _, _ := strings.Cut(footer, "\n")
		batch = strings.TrimSuffix(batch, "\r")
		if batchLine.MatchString(batch) {
			paths, err := g.run(nil, "grep", "-l", "-z", "-F", "-e", batch, tree, "--", "reports/")
			if err != nil || len(bytes.Split(bytes.TrimSuffix(paths, []byte{0}), []byte{0})) != 1 {
				return fmt.Errorf("同じ収集データのレポートが重複しています (%q)。", path)
			}
		}
	}
	return nil
}

const mainRef = "refs/heads/main"
const executionRef = "refs/heads/" + reportBranch

var errExecutionBranch = errors.New("実行専用ブランチ report-submissions のルートで実行してください。")
var errReportPush = errors.New("レポートの変更をローカルに保持しました。Gitの認証・権限・同時更新を確認し、`tech-news sync` で再試行してください。")

func executionBranch(root string) error {
	g := reportGit{root: root, timeout: 5 * time.Second}
	ref, err := g.run(nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSpace(string(ref)) != executionRef {
		return errExecutionBranch
	}
	prefix, err := g.run(nil, "rev-parse", "--show-prefix")
	if err != nil || strings.TrimSpace(string(prefix)) != "" {
		return errExecutionBranch
	}
	return nil
}

func (g reportGit) unfinished() error {
	for _, ref := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD"} {
		if _, err := g.run(nil, "rev-parse", "--quiet", "--verify", ref); err == nil {
			return errors.New("Gitの競合解消または進行中の操作を完了してから再実行してください。")
		}
	}
	unmerged, err := g.run(nil, "ls-files", "-u")
	if err != nil {
		return err
	}
	if len(unmerged) > 0 {
		return errors.New("Gitの競合を解消してから再実行してください。")
	}
	return nil
}

func (g reportGit) push(remote string) error {
	if err := executionBranch(g.root); err != nil {
		return err
	}
	if _, err := g.run(nil, "push", remote, executionRef+":"+executionRef); err != nil {
		return errReportPush
	}
	return nil
}

// A scheduled collection can advance the execution branch between generation
// and push. Retry only the case where the incoming changes are daily data and
// the local history did not modify that directory.
func (g reportGit) pushReports(remote string) error {
	err := g.push(remote)
	if !errors.Is(err, errReportPush) {
		return err
	}
	ref := snapshotRef(remote)
	if _, fetchErr := g.run(nil, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", remote, executionRef+":"+ref); fetchErr != nil {
		return err
	}
	remoteTip, tipErr := g.run(nil, "rev-parse", "--verify", ref+"^{commit}")
	tip := strings.TrimSpace(string(remoteTip))
	if tipErr != nil || !commitPattern.MatchString(tip) {
		return err
	}
	base, baseErr := g.run(nil, "merge-base", "HEAD", tip)
	if baseErr != nil {
		return err
	}
	start := strings.TrimSpace(string(base))
	incoming, incomingErr := g.run(nil, "diff", "--name-only", "--no-renames", "-z", start, tip, "--")
	if incomingErr != nil || len(incoming) == 0 {
		return err
	}
	for _, path := range strings.Split(strings.TrimSuffix(string(incoming), "\x00"), "\x00") {
		if !strings.HasPrefix(path, "data/") {
			return err
		}
	}
	local, localErr := g.run(nil, "diff", "--name-only", start, "HEAD", "--", "data")
	if localErr != nil || len(local) != 0 || executionBranch(g.root) != nil {
		return err
	}
	if _, mergeErr := g.run(nil, "-c", "core.hooksPath=/dev/null", "merge", "--no-edit", tip); mergeErr != nil {
		return err
	}
	return g.push(remote)
}

func (g reportGit) commitPending(names []string) error {
	if len(names) == 0 {
		return nil
	}
	if err := executionBranch(g.root); err != nil {
		return err
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		_, data, err := storedReport(g.root, name)
		if err != nil {
			return err
		}
		if !validMarkdown(data) {
			return errors.New("コミットするレポートのMarkdown形式またはサイズが無効です。")
		}
		paths = append(paths, "reports/"+name)
	}
	if _, err := g.run(nil, append([]string{"add", "--"}, paths...)...); err != nil {
		return err
	}
	changed, err := g.run(nil, append([]string{"diff", "--cached", "--name-only", "HEAD", "--"}, paths...)...)
	if err != nil || len(changed) == 0 {
		return err
	}
	args := append([]string{"-c", "core.hooksPath=/dev/null", "commit", "--only", "-m", "Save tech news report", "--"}, paths...)
	if _, err := g.run(nil, args...); err != nil {
		return errors.New("レポートをローカルに保存しました。Gitの作業状態・user.name・user.emailを確認し、`tech-news sync` で再試行してください。")
	}
	return nil
}

func (g reportGit) sync(remote string) error {
	data, err := g.run(nil, "ls-remote", "--heads", remote, mainRef, executionRef)
	if err != nil {
		return errors.New("リモートのブランチを確認できません。ローカルの変更を保持しました。")
	}
	refs := map[string]string{}
	for line := range strings.Lines(string(data)) {
		id, ref, found := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
		if found && commitPattern.MatchString(id) {
			refs[ref] = id
		}
	}
	main, execution := refs[mainRef], refs[executionRef]
	if main == "" {
		return errors.New("リモートの main が見つかりません。")
	}
	args := []string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", remote, main}
	if execution != "" && execution != main {
		args = append(args, execution)
	}
	if _, err := g.run(nil, args...); err != nil {
		return errors.New("同期に必要なコミットを取得できません。ローカルの変更を保持しました。")
	}
	// Incorporate other users' reports before updating the runtime code.
	for _, commit := range []string{execution, main} {
		if commit == "" {
			continue
		}
		if err := executionBranch(g.root); err != nil {
			return err
		}
		if _, err := g.run(nil, "-c", "core.hooksPath=/dev/null", "merge", "--no-edit", commit); err != nil {
			return errors.New("同期が中断されました。git status で競合や作業中の変更を確認し、解消後に `tech-news sync` を再実行してください。")
		}
	}
	head, err := g.run(nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	return validateReportMerge(g.root, main, strings.TrimSpace(string(head)), true)
}
