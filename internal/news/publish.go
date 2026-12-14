package news

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const reportBranch = "report-submissions"

type reportGit struct {
	root, index string
	timeout     time.Duration
}

func (g reportGit) run(input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	if g.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+g.index)
	}
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	output := limitedOutput{limit: maxInput}
	cmd.Stdout = &output
	err := cmd.Run()
	return output.Bytes(), err
}

func (g reportGit) ref(ref string) (string, error) {
	value, err := g.run(nil, "rev-parse", "--verify", ref)
	id := strings.TrimSpace(string(value))
	if err != nil || !commitPattern.MatchString(id) {
		return "", fmt.Errorf("Gitの参照を確認できません (%s)。", ref)
	}
	return id, nil
}

func (g reportGit) blob(tree, path string) (string, error) {
	out, err := g.run(nil, "ls-tree", "-z", tree, "--", path)
	if err != nil {
		return "", err
	}
	if len(out) == 0 {
		return "", nil
	}
	meta, name, _ := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\t")
	fields := strings.Fields(meta)
	if name != path || len(fields) != 3 || fields[0] != "100644" || fields[1] != "blob" || !commitPattern.MatchString(fields[2]) {
		return "", errors.New("送信先のレポートは通常のMarkdownファイルである必要があります。")
	}
	return fields[2], nil
}

func publishReport(root string, cfg automation, name, revision string, stdout io.Writer) error {
	if cfg.Branch == reportBranch {
		return errors.New("収集用ブランチとレポート送信用ブランチには別の名前を使ってください。")
	}
	lease, err := workspaceLease(root, "report-submit.lock")
	if err != nil {
		return errors.New("別の送信処理が実行中です。")
	}
	defer lease.Close()
	_, data, err := storedReport(root, name)
	if err != nil {
		return err
	}
	if revision != "" && sha(data) != revision {
		return errRevision
	}
	if !validMarkdown(data) {
		return errors.New("空のレポートや上限を超えたレポートは送信できません。")
	}

	temporary, err := os.MkdirTemp("", "tech-news-report-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	g := reportGit{root, filepath.Join(temporary, "index"), time.Duration(cfg.GitTimeout) * time.Second}
	mainRef, queueRef := "refs/heads/main", "refs/heads/"+reportBranch
	remoteRefs, err := g.run(nil, "ls-remote", "--heads", cfg.Remote, mainRef, queueRef)
	if err != nil {
		return errors.New("Gitの送信先に接続できません。リモート設定と認証を確認してください。")
	}
	refs := map[string]string{}
	for line := range strings.Lines(string(remoteRefs)) {
		id, ref, found := strings.Cut(strings.TrimSpace(line), "\t")
		if found && commitPattern.MatchString(id) {
			refs[ref] = id
		}
	}
	main, queue := refs[mainRef], refs[queueRef]
	if main == "" {
		return errors.New("送信先に main ブランチがありません。")
	}
	args := []string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", cfg.Remote, main}
	if queue != "" && queue != main {
		args = append(args, queue)
	}
	if _, err := g.run(nil, args...); err != nil {
		return errors.New("main またはレポート送信用ブランチの取得に失敗しました。")
	}
	parent := main
	if queue != "" {
		if _, err := g.run(nil, "merge-base", "--is-ancestor", queue, main); err != nil {
			parent = queue
		}
	}
	path := "reports/" + name
	current, err := g.blob(parent, path)
	if err != nil {
		return err
	}
	mainBlob, err := g.blob(main, path)
	if err != nil {
		return err
	}
	if parent != main {
		base, err := g.run(nil, "merge-base", main, parent)
		if err != nil {
			return errors.New("main と送信用ブランチの共通履歴を確認できません。")
		}
		before, err := g.blob(strings.TrimSpace(string(base)), path)
		if err != nil {
			return err
		}
		if before != mainBlob && current != mainBlob {
			return errors.New("main と送信用ブランチに異なる変更があります。最新の内容を確認してください。")
		}
	}
	blob, err := g.run(data, "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(blob))
	receipt := filepath.Join(root, ".work", "report-submissions")
	if _, err = dir(receipt, true, 0700); err != nil {
		return err
	}
	record := filepath.Join(receipt, sha([]byte(cfg.Remote))+"-"+name)
	if id == current {
		fmt.Fprintln(stdout, "同じ内容がすでに送信されています。")
		return atomicWrite(record, []byte(id), true)
	}
	head, err := g.blob("HEAD", path)
	if err != nil {
		return err
	}
	last, err := readText(record)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if current != head && (current == "" || current != string(last)) {
		return errors.New("同じ名前のレポートが送信先で更新されています。最新の版を取得してから編集してください。")
	}
	if _, err = g.run(nil, "read-tree", parent); err != nil {
		return err
	}
	if _, err = g.run(nil, "update-index", "--add", "--cacheinfo", "100644,"+id+","+path); err != nil {
		return err
	}
	tree, err := g.run(nil, "write-tree")
	if err != nil {
		return err
	}
	commit, err := g.run(nil, "commit-tree", strings.TrimSpace(string(tree)), "-p", parent, "-m", "Submit report "+name)
	if err != nil {
		return errors.New("送信用コミットを作成できません。Gitの user.name と user.email を確認してください。")
	}
	// Bind the update to the exact remote state. The parent is always a descendant of that state.
	if _, err = g.run(nil, "push", "--force-with-lease="+queueRef+":"+queue, cfg.Remote, strings.TrimSpace(string(commit))+":"+queueRef); err != nil {
		return errors.New("送信できませんでした。認証、ブランチの権限、同時更新を確認して再試行してください。")
	}
	fmt.Fprintln(stdout, "夜間マージ用ブランチへ送信しました。")
	return atomicWrite(record, []byte(id), true)
}

func validateReportMerge(root, base, tree string) error {
	g := reportGit{root: root, timeout: time.Minute}
	changes, err := g.run(nil, "diff", "--raw", "--no-abbrev", "--no-renames", "-z", base, tree, "--")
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
