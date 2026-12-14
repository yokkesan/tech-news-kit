package news

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const editedReportMarker = "<!-- tech-news-edited v1 -->"

var errRevision = errors.New("別の操作で内容が更新されました。最新の内容を開いてから編集してください。")

func validDay(day string) bool {
	_, err := time.Parse("2006-01-02", day)
	return dayPattern.MatchString(day) && err == nil
}

func validReportName(name string) bool {
	if !reportPattern.MatchString(name) {
		return false
	}
	_, err := time.Parse("2006-01-02_150405", name[:17])
	return err == nil
}

func validMarkdown(data []byte) bool {
	return len(data) <= maxInput && utf8.Valid(data) &&
		strings.TrimSpace(string(data)) != "" && !strings.ContainsRune(string(data), 0)
}

func storedReport(root, name string) (string, []byte, error) {
	if !validReportName(name) {
		return "", nil, errors.New("レポート名が無効です。")
	}
	directory, err := dir(filepath.Join(root, "reports"), false, 0)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(directory, name)
	data, err := readText(path)
	return path, data, err
}

// The footer is used by history and batch deduplication. Keep it outside the editor.
func splitReport(data string) (body, footer string) {
	body = strings.TrimRight(data, " \t\r\n")
	start := len(body)
	last := strings.LastIndexByte(body, '\n')
	if last >= 0 && historyLine.MatchString(strings.TrimSuffix(body[last+1:], "\r")) {
		start = last + 1
		before := strings.LastIndexByte(body[:last], '\n')
		if batchLine.MatchString(strings.TrimSuffix(body[before+1:last], "\r")) {
			start = before + 1
		}
	}
	end := start
	if end < len(body) {
		end--
	}
	before := strings.LastIndexByte(body[:end], '\n')
	if strings.TrimSuffix(body[before+1:end], "\r") == editedReportMarker {
		start = before + 1
	}
	if start == len(body) {
		return data, ""
	}
	return strings.TrimRight(body[:start], "\r\n") + "\n", body[start:] + "\n"
}

func saveEditedReport(root, name, markdown, revision string) ([]byte, error) {
	if !validReportName(name) || !digestPattern.MatchString(revision) || !validMarkdown([]byte(markdown)) {
		return nil, errors.New("レポート名、更新情報、Markdownを確認してください。")
	}
	directory, err := dir(filepath.Join(root, "reports"), false, 0)
	if err != nil {
		return nil, err
	}
	lease, err := lock(filepath.Join(directory, ".publish.lock"), true)
	if err != nil {
		return nil, errRevision
	}
	defer lease.Close()
	path, current, err := storedReport(root, name)
	if err != nil {
		return nil, err
	}
	if sha(current) != revision {
		return nil, errRevision
	}
	// Reject edits that introduce another metadata footer.
	for _, line := range linesOf(markdown) {
		if historyLine.MatchString(line) || batchLine.MatchString(line) || line == editedReportMarker {
			return nil, errors.New("Markdown本文に内部の管理コメントは記入できません。")
		}
	}
	_, footer := splitReport(string(current))
	footer = strings.TrimPrefix(footer, editedReportMarker+"\n")
	footer = strings.TrimPrefix(footer, editedReportMarker+"\r\n")
	document := strings.TrimRight(markdown, "\r\n") + "\n\n" + editedReportMarker + "\n" + footer
	data := []byte(document)
	if !validMarkdown(data) {
		return nil, errors.New("レポートが保存上限を超えました。")
	}
	if err := atomicWrite(path, data, true); err != nil {
		return nil, err
	}
	return data, nil
}

func reportNames(root string) ([]string, error) {
	directory, err := dir(filepath.Join(root, "reports"), false, 0)
	if err != nil {
		return nil, err
	}
	paths, err := existingFiles(directory, "", reportPattern)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for i := len(paths) - 1; i >= 0; i-- {
		if name := filepath.Base(paths[i]); validReportName(name) {
			names = append(names, name)
		}
	}
	return names, nil
}

func workspaceLease(root, name string) (*os.File, error) {
	work, err := dir(filepath.Join(root, ".work"), true, 0755)
	if err != nil {
		return nil, err
	}
	return lock(filepath.Join(work, name), true)
}
