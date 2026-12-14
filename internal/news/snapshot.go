package news

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const archiveVersion = 2

var dayFile = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}\.json$`)
var branchPattern = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9_-]*/)*[A-Za-z0-9][A-Za-z0-9_-]{0,79}$`)
var remotePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,49}$`)
var commitPattern = regexp.MustCompile(`^[a-f0-9]{40,64}$`)
var referencePattern = regexp.MustCompile(`(?i)^(?:CVE-[0-9]{4}-[0-9]{4,12}|GHSA-[23456789cfghjmpqrvwx]{4}(?:-[23456789cfghjmpqrvwx]{4}){2})$`)
var sensitivePath = regexp.MustCompile(`(?i)%|@|\?|#|\\|[\x00-\x20\x7f]|(?:^|[/._-])(?:token|tokens|secret|secrets|login|oauth|password|private|preview|draft|invite|unlisted|share|shared)(?:[/._-]|$)|(?:github_pat_|gh[pousr]_|sk-(?:proj-)?)[a-z0-9_-]{12,}|\b[0-9a-f]{24,}\b|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|[a-z0-9_-]{100,}`)
var jvnEscapedHash = regexp.MustCompile(`(?i)(JVNVU|JVN)%23`)
var reasonPattern = regexp.MustCompile(`^(?:dns|timeout|http_[345][0-9]{2}|fetch_failed|partial|alternate)$`)
var httpReason = regexp.MustCompile(`HTTP ([345][0-9]{2})`)
var statuses = []string{"ok", "partial", "fallback", "failed"}
var dateKinds = []string{"published", "updated_or_listed", "updated", "kev_added", "nvd_published", "listed"}
var severityScores = map[string]float64{"low": 2, "medium": 5, "moderate": 5, "high": 8, "critical": 9}

func (cfg automation) validate() error {
	if cfg.Branch == reportBranch || !branchPattern.MatchString(cfg.Branch) || len(cfg.Branch) > 120 || !remotePattern.MatchString(cfg.Remote) {
		return errors.New("automation.data_branch または git_remote の形式が無効です。")
	}
	if (cfg.MaxAge != nil && !between(*cfg.MaxAge, 1, 720)) || !between(cfg.CandidateLimit, 1, 250) ||
		!between(cfg.GitTimeout, 5, 300) || !between(cfg.CodexTimeout, 60, 3600) || !between(cfg.MaxBatches, 1, 20) {
		return errors.New("settings.json の automation を確認してください。")
	}
	if cfg.AuthStore != nil && !slices.Contains([]string{"file", "keyring", "auto"}, *cfg.AuthStore) {
		return errors.New("codex_auth_store は file、keyring、auto のいずれかを指定してください。")
	}
	return nil
}
func publicURL(raw string, cfg settings, s source) (string, error) {
	if s.archive == nil {
		return "", errors.New("既知の公開記事URLに一致しません。")
	}
	link, err := safeURL(raw, cfg.Excluded, s.ArchiveHosts)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(link.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	if s.ID == "jvn" {
		path = jvnEscapedHash.ReplaceAllString(path, "${1}")
	}
	decoded := path
	for range 2 {
		if next, err := url.PathUnescape(decoded); err == nil {
			decoded = next
		}
	}
	if sensitivePath.MatchString(decoded) || !s.archive.MatchString(path) {
		return "", errors.New("既知の公開記事URLに一致しません。")
	}
	base := "https://" + link.Hostname() + path
	if s.Query == nil || base != s.Query.URL {
		return base, nil
	}
	if strings.Count(link.RawQuery, "&") >= 64 {
		return "", errors.New("公開識別子を確認できません。")
	}
	params, err := url.ParseQuery(link.RawQuery)
	if err != nil {
		return "", err
	}
	values := map[string]bool{}
	for _, value := range params[s.Query.Key] {
		if s.Query.pattern.MatchString(value) {
			values[value] = true
		}
	}
	if len(values) != 1 {
		return "", errors.New("公開識別子を確認できません。")
	}
	for value := range values {
		return base + "?" + url.Values{s.Query.Key: {value}}.Encode(), nil
	}
	panic("unreachable")
}
func normalizedMoment(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	m, err := parseMoment(str(raw))
	if err != nil {
		return "", err
	}
	if !m.dateOnly {
		m.Time = m.In(jst)
	}
	return m.iso(), nil
}
func publicCandidate(row object, s source, cfg settings, seenAt string) (object, error) {
	ref := str(row["reference"])
	address, err := publicURL(str(row["url"]), cfg, s)
	if err != nil {
		address, err = publicURL(ref, cfg, s)
	}
	if err != nil {
		return nil, err
	}
	observed, err := normalizedMoment(row["source_datetime"])
	if err != nil {
		return nil, err
	}
	if seenAt != "" && observed != "" {
		m, _ := parseMoment(observed)
		seen, e := parseMoment(seenAt)
		if e != nil || (!m.dateOnly && m.After(seen.Time)) {
			return nil, errors.New("候補の公開日時が取得時刻より後です。")
		}
	}
	kind := str(row["date_kind"])
	if observed == "" && s.date != nil {
		link, _ := url.Parse(address)
		if match := s.date.FindStringSubmatch(link.EscapedPath()); len(match) > 1 {
			observed, err = normalizedMoment(match[1])
			if err != nil {
				return nil, err
			}
			kind = "listed"
		}
	}
	safe := object{"url": address, "source_datetime": nil, "date_kind": nil, "reference": nil}
	if observed != "" {
		safe["source_datetime"] = observed
	}
	if slices.Contains(dateKinds, kind) {
		safe["date_kind"] = kind
	}
	if referencePattern.MatchString(ref) {
		safe["reference"] = strings.ToUpper(ref)
	}
	if at := first(seenAt, str(row["seen_at"])); at != "" {
		safe["seen_at"], err = normalizedMoment(at)
		if err != nil {
			return nil, err
		}
	}
	if s.Category == "security" {
		severity := strings.ToLower(str(row["severity"]))
		if severityScores[severity] > 0 {
			safe["severity"] = severity
		}
		if n, ok := number(row["cvss"]); ok && n >= 0 && n <= 10 {
			safe["cvss"] = row["cvss"]
		}
		if (s.Method == "kev" || s.Method == "nvd") && boolean(row["exploited"]) {
			safe["exploited"] = true
		}
	}
	return safe, nil
}
func normalizeSources(rows []any, sources []source, cfg settings, seenAt string) ([]any, error) {
	byID := map[string]object{}
	for _, value := range rows {
		row := obj(value)
		id := str(row["id"])
		if id == "" || byID[id] != nil {
			return nil, errors.New("収集結果の情報源IDが無効、または重複しています。")
		}
		byID[id] = row
	}
	used := map[string]bool{}
	result := []any{}
	for _, s := range enabledSources(sources) {
		row := byID[s.ID]
		if row == nil {
			continue
		}
		status := str(row["status"])
		raw := arr(row["candidates"])
		if !slices.Contains(statuses, status) || raw == nil || len(raw) > s.Limit {
			return nil, errors.New("収集結果の形式または候補件数が無効です。")
		}
		candidates := []any{}
		if status != "failed" {
			for _, item := range raw {
				candidate, err := publicCandidate(obj(item), s, cfg, seenAt)
				if err != nil {
					continue
				}
				link := str(candidate["url"])
				if !used[link] {
					used[link] = true
					candidates = append(candidates, candidate)
				}
			}
		}
		result = append(result, object{"id": s.ID, "name": s.Name, "category": s.Category, "web_url": s.Web, "status": status, "candidates": candidates})
	}
	return result, nil
}

func identity(day string, rows []any, version int64) (string, error) {
	sources := slices.Clone(rows)
	sort.SliceStable(sources, func(i, j int) bool { return str(obj(sources[i])["id"]) < str(obj(sources[j])["id"]) })
	key := make([]any, 0, len(sources))
	for _, value := range sources {
		s := obj(value)
		items := slices.Clone(arr(s["candidates"]))
		if str(s["id"]) == "" || items == nil {
			return "", errors.New("日次データの候補が無効です。")
		}
		sort.SliceStable(items, func(i, j int) bool { return str(obj(items[i])["url"]) < str(obj(items[j])["url"]) })
		if slices.ContainsFunc(items, func(item any) bool { return str(obj(item)["url"]) == "" }) {
			return "", errors.New("日次データの候補が無効です。")
		}
		if version == 1 {
			key = append(key, []any{s["id"], s["status"], items})
			continue
		}
		for i, item := range items {
			evidence := maps.Clone(obj(item))
			delete(evidence, "seen_at")
			items[i] = evidence
		}
		key = append(key, []any{s["id"], items})
	}
	payload, err := jsonBytes([]any{day, key})
	if err != nil {
		return "", err
	}
	return sha(payload), nil
}
func errorKind(message, status string) any {
	if status == "ok" {
		return nil
	}
	if strings.Contains(message, "名前解決") {
		return "dns"
	}
	if match := httpReason.FindStringSubmatch(message); match != nil {
		return "http_" + match[1]
	}
	if strings.Contains(message, "タイムアウト") {
		return "timeout"
	}
	return map[string]string{"failed": "fetch_failed", "partial": "partial", "fallback": "alternate"}[status]
}
func newAttempt(collection object, sources []source, cfg settings, now time.Time) (object, error) {
	raw := arr(collection["sources"])
	at, day := dateTime(now), now.Format("2006-01-02")
	rows, err := normalizeSources(raw, sources, cfg, at)
	if err != nil {
		return nil, err
	}
	receipts := make([]any, 0, len(raw))
	for _, value := range raw {
		row := obj(value)
		receipts = append(receipts, object{"id": row["id"], "status": row["status"], "received": len(arr(row["candidates"])), "reason": errorKind(str(row["detail"]), str(row["status"]))})
	}
	id, err := identity(day, rows, archiveVersion)
	if err != nil {
		return nil, err
	}
	return object{"version": archiveVersion, "date": day, "snapshot_id": id,
		"collection":   object{"window_start": collection["window_start"], "window_end": collection["window_end"], "sources": rows},
		"last_attempt": object{"at": at, "sources": receipts}}, nil
}
func period(collection object) (time.Time, time.Time, error) {
	start, e1 := parseMoment(str(collection["window_start"]))
	end, e2 := parseMoment(str(collection["window_end"]))
	if e1 != nil || e2 != nil || start.dateOnly || end.dateOnly || !end.After(start.Time) || end.Sub(start.Time) > 720*time.Hour {
		return time.Time{}, time.Time{}, errors.New("日次データの対象期間が無効です。")
	}
	return start.In(jst), end.In(jst), nil
}
func healthy(rows []any) bool {
	return slices.ContainsFunc(rows, func(row any) bool { return str(obj(row)["status"]) != "failed" })
}

type evidencePriority struct {
	exploited bool
	score     float64
	reference bool
	time      time.Time
}

func priority(row object) evidencePriority {
	rank := evidencePriority{exploited: boolean(row["exploited"]), score: severityScores[str(row["severity"])], reference: str(row["reference"]) != ""}
	if score, ok := number(row["cvss"]); ok {
		rank.score = score
	}
	if m, err := parseMoment(str(row["source_datetime"])); err == nil {
		rank.time = m.Time
		if m.dateOnly {
			rank.time, _ = m.bounds(jst)
		}
	}
	return rank
}
func comparePriority(a, b evidencePriority) bool {
	if a.exploited != b.exploited {
		return a.exploited
	}
	if a.score != b.score {
		return a.score > b.score
	}
	if a.reference != b.reference {
		return a.reference
	}
	return a.time.After(b.time)
}
func mergeDay(old, current object, sources []source, cfg settings) (object, error) {
	start, end, err := period(current)
	if err != nil {
		return nil, err
	}
	_, oldEnd, err := period(old)
	if err != nil {
		return nil, err
	}
	prior, err := normalizeSources(arr(old["sources"]), sources, cfg, "")
	if err != nil {
		return nil, err
	}
	oldByID := map[string]object{}
	for _, value := range prior {
		row := obj(value)
		oldByID[str(row["id"])] = row
	}
	limits := map[string]int{}
	for _, s := range sources {
		limits[s.ID] = s.Limit
	}
	merged := []any{}
	for _, value := range arr(current["sources"]) {
		row := obj(value)
		id, status := str(row["id"]), str(row["status"])
		if (status == "failed" || status == "partial") && oldByID[id] != nil {
			raw := arr(row["candidates"])
			candidates := slices.Clone(raw)
			used := map[string]bool{}
			for _, v := range raw {
				used[str(obj(v)["url"])] = true
			}
			for _, v := range arr(oldByID[id]["candidates"]) {
				item := maps.Clone(obj(v))
				link := str(item["url"])
				if used[link] {
					continue
				}
				at := first(str(item["seen_at"]), dateTime(oldEnd))
				m, err := parseMoment(first(str(item["source_datetime"]), at))
				if err != nil || m.window(start, end, nil) == "outside" {
					continue
				}
				item["seen_at"] = at
				candidates = append(candidates, item)
				used[link] = true
			}
			if len(candidates) > len(raw) {
				sort.SliceStable(candidates, func(i, j int) bool {
					return comparePriority(priority(obj(candidates[i])), priority(obj(candidates[j])))
				})
				row = maps.Clone(row)
				row["status"] = "partial"
				row["candidates"] = candidates[:min(limits[id], len(candidates))]
			}
		}
		merged = append(merged, row)
	}
	rows, err := normalizeSources(merged, sources, cfg, "")
	if err != nil {
		return nil, err
	}
	result := maps.Clone(current)
	result["sources"] = rows
	return result, nil
}
func readSnapshot(snapshot object, name string, now time.Time) (object, error) {
	version, ok := integerValue(snapshot["version"])
	if !ok || (version != 1 && version != archiveVersion) || !dayFile.MatchString(name) || str(snapshot["date"])+".json" != name {
		return nil, errors.New("日次データの版またはファイル名が無効です。")
	}
	collection := obj(snapshot["collection"])
	_, end, err := period(collection)
	if err != nil || end.Format("2006-01-02") != str(snapshot["date"]) || end.After(now) {
		return nil, errors.New("日次データの対象期間が無効です。")
	}
	rows := arr(collection["sources"])
	token := str(snapshot["snapshot_id"])
	if rows == nil || len(rows) > 200 || !digestPattern.MatchString(token) {
		return nil, errors.New("日次データの内容と識別子が一致しません。")
	}
	id, err := identity(str(snapshot["date"]), rows, version)
	if err != nil || id != token {
		return nil, errors.New("日次データの内容と識別子が一致しません。")
	}
	return collection, nil
}
func keys(row object, names ...string) bool {
	if len(row) != len(names) {
		return false
	}
	for _, name := range names {
		if _, ok := row[name]; !ok {
			return false
		}
	}
	return true
}
func sameJSON(a, b any) bool {
	left, e1 := jsonBytes(a)
	right, e2 := jsonBytes(b)
	return e1 == nil && e2 == nil && bytes.Equal(left, right)
}
func readHandoff(directory string, sources []source, cfg settings, now time.Time) (object, error) {
	if _, err := dir(directory, false, 0); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 1 || !dayFile.MatchString(files[0].Name()) {
		return nil, errors.New("日次JSONが1ファイルだけ必要です。")
	}
	var attempt object
	if err = readJSON(filepath.Join(directory, files[0].Name()), &attempt); err != nil {
		return nil, err
	}
	collection, err := readSnapshot(attempt, files[0].Name(), now)
	if err != nil {
		return nil, err
	}
	_, end, _ := period(collection)
	v, _ := integerValue(attempt["version"])
	if v != archiveVersion || now.Sub(end) > 24*time.Hour || !keys(attempt, "version", "date", "snapshot_id", "collection", "last_attempt") {
		return nil, errors.New("受け渡しデータの形式または鮮度が無効です。")
	}
	enabled := enabledSources(sources)
	rows := arr(collection["sources"])
	normalized, err := normalizeSources(rows, enabled, cfg, dateTime(end))
	if err != nil || !sameJSON(rows, normalized) || len(rows) != len(enabled) || !keys(collection, "window_start", "window_end", "sources") {
		return nil, errors.New("受け渡しデータに未許可の候補またはフィールドがあります。")
	}
	last := obj(attempt["last_attempt"])
	receipts := arr(last["sources"])
	if !keys(last, "at", "sources") || str(last["at"]) != dateTime(end) || len(receipts) != len(enabled) {
		return nil, errors.New("取得結果の形式が無効です。")
	}
	for i, s := range enabled {
		row, receipt := obj(rows[i]), obj(receipts[i])
		status := str(row["status"])
		count, ok := integerValue(receipt["received"])
		if s.ID != str(row["id"]) || !keys(receipt, "id", "status", "received", "reason") ||
			s.ID != str(receipt["id"]) || status != str(receipt["status"]) || !ok ||
			count < int64(len(arr(row["candidates"]))) || count > int64(s.Limit) || (status == "failed" && count != 0) ||
			(status == "ok" && receipt["reason"] != nil) || (status != "ok" && !reasonPattern.MatchString(str(receipt["reason"]))) {
			return nil, errors.New("取得結果と収集データが一致しません。")
		}
	}
	return attempt, nil
}
func storeDaily(directory, summaryDir string, attempt object, sources []source, cfg settings, stderr io.Writer) (string, bool, error) {
	path, err := dir(directory, true, 0755)
	if err != nil {
		return "", false, err
	}
	if summaryDir != "" {
		a, e1 := filepath.Abs(path)
		b, e2 := filepath.Abs(summaryDir)
		if e1 != nil || e2 != nil || a == b {
			return "", false, errors.New("日次データとサマリーには別々の保存先を指定してください。")
		}
		if _, err = dir(summaryDir, true, 0755); err != nil {
			return "", false, err
		}
		ar, e1 := filepath.EvalSymlinks(a)
		br, e2 := filepath.EvalSymlinks(b)
		if e1 != nil || e2 != nil || ar == br {
			return "", false, errors.New("日次データとサマリーには別々の保存先を指定してください。")
		}
	}
	filename := str(attempt["date"]) + ".json"
	if !dayFile.MatchString(filename) {
		return "", false, errors.New("日次データのファイル名が無効です。")
	}
	target := filepath.Join(path, filename)
	current := obj(attempt["collection"])
	isHealthy := healthy(arr(current["sources"]))
	lease, err := lock(filepath.Join(path, ".collect.lock"), false)
	if err != nil {
		return "", false, err
	}
	defer lease.Close()
	var old object
	err = readJSON(target, &old)
	if err == nil {
		at, e1 := parseMoment(str(obj(attempt["last_attempt"])["at"]))
		oldAt, e2 := parseMoment(str(obj(old["last_attempt"])["at"]))
		if e1 != nil || e2 != nil || at.dateOnly || oldAt.dateOnly || oldAt.After(at.Time) {
			return "", false, errors.New("新しい収集結果が既に保存されています。")
		}
		previous, err := readSnapshot(old, filename, at.Time)
		if err != nil {
			return "", false, err
		}
		if isHealthy {
			merged, err := mergeDay(previous, current, sources, cfg)
			if err != nil {
				return "", false, err
			}
			id, err := identity(str(attempt["date"]), arr(merged["sources"]), archiveVersion)
			if err != nil {
				return "", false, err
			}
			attempt["collection"], attempt["snapshot_id"] = merged, id
		} else {
			attempt["collection"], attempt["snapshot_id"], attempt["version"] = previous, old["snapshot_id"], old["version"]
		}
	} else if !os.IsNotExist(err) {
		return "", false, err
	}
	data, err := jsonBytes(attempt)
	if err != nil {
		return "", false, err
	}
	if len(data) > maxInput {
		return "", false, errors.New("日次データが保存上限を超えました。")
	}
	if err = atomicWrite(target, data, true); err != nil {
		return "", false, err
	}
	if summaryDir != "" {
		if err = storeSummary(summaryDir, filename, attempt, stderr); err != nil {
			return "", false, err
		}
	}
	return filename, isHealthy, nil
}
func storeSummary(directory, filename string, snapshot object, stderr io.Writer) error {
	path := filepath.Join(directory, filename)
	saved := map[string]int{}
	count := 0
	for _, v := range arr(obj(snapshot["collection"])["sources"]) {
		row := obj(v)
		n := len(arr(row["candidates"]))
		saved[str(row["id"])] = n
		count += n
	}
	last := obj(snapshot["last_attempt"])
	rows := []any{}
	for _, v := range arr(last["sources"]) {
		row := maps.Clone(obj(v))
		row["saved"] = saved[str(row["id"])]
		fmt.Fprintf(stderr, "%s\t%s\treceived=%v\tsaved=%v\treason=%s\n", row["id"], row["status"], row["received"], row["saved"], first(str(row["reason"]), "-"))
		rows = append(rows, row)
	}
	summary := object{"snapshot_id": snapshot["snapshot_id"], "candidate_count": count, "sources": rows}
	var previous object
	if err := readJSON(path, &previous); err == nil {
		if previous == nil {
			return errors.New("既存の収集サマリーの形式が無効です。")
		}
		delete(previous, "collected_at")
		if sameJSON(previous, summary) {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	summary["collected_at"] = last["at"]
	data, err := jsonBytes(summary)
	if err != nil {
		return err
	}
	return atomicWrite(path, data, true)
}

type gitDataError string

func (e gitDataError) Error() string { return string(e) }

type limitedOutput struct {
	bytes.Buffer
	limit int
}

func (b *limitedOutput) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.Len() {
		return 0, errors.New("出力サイズの上限を超えました。")
	}
	return b.Buffer.Write(data)
}
func gitCall(root string, cfg automation, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.GitTimeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	cmd.WaitDelay = 2 * time.Second
	output := limitedOutput{limit: maxInput}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, gitDataError("Gitによる収集データ取得がタイムアウトしました。")
		}
		return nil, gitDataError("収集データ用ブランチをGitで読み取れません。リモート、ブランチ、SSH認証を確認してください。")
	}
	return output.Bytes(), nil
}
func snapshotCommit(root string, cfg automation, refresh bool) (string, error) {
	ref := "refs/tech-news-kit/" + cfg.Remote + "/" + cfg.Branch
	if refresh {
		if _, err := gitCall(root, cfg, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", cfg.Remote, "refs/heads/"+cfg.Branch+":"+ref); err != nil {
			return "", err
		}
	}
	data, err := gitCall(root, cfg, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil && !refresh {
		data, err = gitCall(root, cfg, "rev-parse", "--verify", "refs/remotes/"+cfg.Remote+"/"+cfg.Branch+"^{commit}")
	}
	commit := strings.TrimSpace(string(data))
	if err != nil || !commitPattern.MatchString(commit) {
		return "", errors.New("収集ブランチのコミットを確認できません。")
	}
	return commit, nil
}

func visitSnapshots(root string, cfg settings, sources []source, now time.Time, day string, stderr io.Writer, visit func(string, object) bool) error {
	a := cfg.Automation
	commit, err := snapshotCommit(root, a, true)
	if err != nil {
		return err
	}
	bytes, err := gitCall(root, a, "ls-tree", "-z", "--name-only", commit+":data")
	if err != nil {
		return err
	}
	names := strings.Split(string(bytes), "\x00")
	slices.Sort(names)
	today := now.In(jst).Format("2006-01-02")
	for _, name := range names {
		if !dayFile.MatchString(name) || name[:10] > today || (day != "" && name[:10] != day) {
			continue
		}
		if a.MaxAge != nil && name[:10] < now.Add(-time.Duration(*a.MaxAge)*time.Hour).In(jst).Format("2006-01-02") {
			continue
		}
		location := commit + ":data/" + name
		bytes, err = gitCall(root, a, "cat-file", "-s", location)
		if err != nil {
			return err
		}
		size, err := strconv.Atoi(strings.TrimSpace(string(bytes)))
		if err != nil {
			return err
		}
		if size > maxInput {
			fmt.Fprintf(stderr, "%s は読み取り上限を超えたため保留します。\n", name)
			continue
		}
		bytes, err = gitCall(root, a, "cat-file", "blob", location)
		if err != nil {
			return err
		}
		var snapshot object
		if err = decode(bytes, &snapshot); err == nil {
			var collection object
			collection, err = readSnapshot(snapshot, name, now)
			if err == nil {
				_, end, _ := period(collection)
				if a.MaxAge != nil && now.Sub(end) > time.Duration(*a.MaxAge)*time.Hour {
					continue
				}
				var rows []any
				rows, err = normalizeSources(arr(collection["sources"]), sources, cfg, "")
				if err == nil && healthy(rows) {
					collection["sources"] = rows
					if !visit(str(snapshot["snapshot_id"]), collection) {
						return nil
					}
				}
			}
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s はデータ形式または対象期間を確認できないため保留します。\n", name)
		}
	}
	return nil
}
