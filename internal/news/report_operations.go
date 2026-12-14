package news

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// withReportChanges serializes CLI and editor operations in one execution worktree.
// The queue survives a failed local commit; a failed push leaves the commit on the branch.
func withReportChanges(root string, cfg automation, sync bool, work func(func(string) error) error) error {
	if err := executionBranch(root); err != nil {
		return err
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	lease, err := workspaceLease(root, "report-changes.lock")
	if err != nil {
		return errors.New("このワークツリーで別のレポート操作が実行中です。")
	}
	defer lease.Close()

	g := reportGit{root: root, timeout: time.Duration(cfg.GitTimeout) * time.Second}
	if err := g.unfinished(); err != nil {
		return err
	}
	journal := filepath.Join(root, ".work", "pending-reports.json")
	names := []string{}
	if err := readJSON(journal, &names); err != nil && !os.IsNotExist(err) {
		return err
	}
	queue := func(path string) error {
		name := filepath.Base(path)
		if !validReportName(name) {
			return errors.New("レポート名が無効です。")
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		data, err := jsonBytes(names)
		if err != nil {
			return err
		}
		return atomicWrite(journal, data, true)
	}
	var workErr error
	if work != nil {
		workErr = work(queue)
	}
	if len(names) > 0 {
		if err := g.commitPending(names); err != nil {
			return errors.Join(workErr, err)
		}
		if err := os.Remove(journal); err != nil && !os.IsNotExist(err) {
			return errors.Join(workErr, err)
		}
	}
	if sync {
		if err := g.sync(cfg.Remote); err != nil {
			return err
		}
	} else if workErr != nil && len(names) == 0 {
		return workErr
	}
	push := g.pushReports
	if sync {
		push = g.push
	}
	if err := push(cfg.Remote); err != nil {
		// A success-status collection message must never hide a failed push.
		var status commandStatus
		if errors.As(workErr, &status) && status.code == 0 {
			return err
		}
		return errors.Join(workErr, err)
	}
	return workErr
}

func managedBatch(root string, cfg settings, sources []source, now time.Time, day string, stderr io.Writer) (batchResult, error) {
	var result batchResult
	err := withReportChanges(root, cfg.Automation, false, func(queue func(string) error) error {
		var err error
		result, err = generateBatch(root, cfg, sources, now, day, stderr, queue)
		return err
	})
	return result, err
}
