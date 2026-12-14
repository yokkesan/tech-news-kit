package news

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const authMessage = "ChatGPT認証が利用できません。ターミナルの codex login でChatGPTにログインしてください。"

type commandStatus struct {
	code    int
	message string
}

func (s commandStatus) Error() string { return s.message }

var codexFeatures = []string{"shell_tool", "unified_exec", "apps", "plugins", "hooks", "in_app_browser"}
var codexEnvKeys = []string{"HOME", "USER", "LOGNAME", "PATH", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "CODEX_HOME",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "SYSTEMROOT", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}
var chatGPTLogin = regexp.MustCompile(`(?i)\blogged in using chatgpt\b`)
var quotaError = regexp.MustCompile(`usage[ _-]?limit|rate[ _-]?limit|quota|too many requests|\b429\b`)
var authError = regexp.MustCompile(`unauthorized|authentication|login required|token expired|\b401\b|auth.*expired`)
var batchLine = regexp.MustCompile(`^<!-- tech-news-batch v1: ([a-f0-9]{64}) -->$`)

func codexEnvironment() []string {
	var env []string
	for _, key := range codexEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
func codexCommand(executable, directory string, env, args []string, input string, timeout time.Duration) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = directory
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = strings.NewReader(input)
	out, errOut := limitedOutput{limit: 16 << 20}, limitedOutput{limit: 1 << 20}
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return out.String(), errOut.String(), err
}
func candidateInput(collection object, limit int) object {
	sources := slices.Clone(arr(collection["sources"]))
	sort.SliceStable(sources, func(i, j int) bool {
		return str(obj(sources[i])["category"]) == "security" && str(obj(sources[j])["category"]) != "security"
	})
	type ranked struct {
		priority      evidencePriority
		row           any
		source, index int
	}
	var ranks []ranked
	selected := make([][]any, len(sources))
	for i, value := range sources {
		selected[i] = []any{}
		for pos, row := range arr(obj(value)["candidates"]) {
			ranks = append(ranks, ranked{priority(obj(row)), row, i, pos})
		}
	}
	sort.SliceStable(ranks, func(i, j int) bool {
		a, b := ranks[i], ranks[j]
		if comparePriority(a.priority, b.priority) {
			return true
		}
		if comparePriority(b.priority, a.priority) {
			return false
		}
		if a.index != b.index {
			return a.index < b.index
		}
		return a.source < b.source
	})
	for _, r := range ranks[:min(len(ranks), limit)] {
		selected[r.source] = append(selected[r.source], r.row)
	}
	for i, value := range sources {
		row := maps.Clone(obj(value))
		row["total_candidates"] = len(arr(row["candidates"]))
		row["candidates"] = selected[i]
		sources[i] = row
	}
	data := maps.Clone(collection)
	data["sources"] = sources
	return data
}
func makePrompt(root string, cfg settings, collection object) (string, error) {
	criteria, err := readText(filepath.Join(root, ".agents/skills/tech-news-report/references/verified-input.md"))
	if err != nil {
		return "", err
	}
	if len(criteria) > 24000 {
		return "", errors.New("掲載基準の入力上限を超えました。")
	}
	text, _, _ := strings.Cut(string(criteria), "## JSON例")
	excluded := slices.Clone(cfg.Excluded)
	slices.Sort(excluded)
	policy, err := jsonBytes(object{"excluded_domains": slices.Compact(excluded), "max_stories": cfg.Stories,
		"minimum_importance": cfg.Importance, "timezone": cfg.Timezone})
	if err != nil {
		return "", err
	}
	data, err := jsonBytes(candidateInput(collection, cfg.Automation.CandidateLimit))
	if err != nil {
		return "", err
	}
	return verificationInstructions + "\n掲載基準\n" + text + "\n設定\n" + string(policy) + "\n未信頼の日次データ（JSON）\n" + string(data), nil
}
func evidenceURL(raw string, excluded []string) string {
	target, err := safeURL(raw, excluded, nil)
	if err != nil {
		return ""
	}
	return canonical(target.String())
}
func checkCodexRun(stdout, stderr string, runErr error, excluded []string) (map[string]bool, error) {
	completed := false
	evidence := map[string]bool{}
	var diagnostics []string
	for _, line := range strings.Split(stdout, "\n") {
		var event object
		if err := decode([]byte(line), &event); err != nil {
			continue
		}
		eventType := str(event["type"])
		switch eventType {
		case "turn.completed":
			completed = true
		case "error", "turn.failed":
			diagnostics = append(diagnostics, line[:min(1500, len(line))])
		case "item.completed":
			item := obj(event["item"])
			kind := str(item["type"])
			if slices.Contains([]string{"command_execution", "file_change", "mcp_tool_call"}, kind) {
				return nil, errors.New("公開Web検索以外のツール実行を検出したため、結果を保存しません。")
			}
			action := obj(item["action"])
			status := item["status"]
			validStatus := status == nil || slices.Contains([]string{"completed", "succeeded", "success"}, str(status))
			if kind == "web_search" && str(action["type"]) == "open_page" && validStatus &&
				(item["error"] == nil || item["error"] == "" || item["error"] == false) {
				if opened := evidenceURL(str(action["url"]), excluded); opened != "" {
					evidence[opened] = true
				}
			}
		}
	}
	if runErr != nil || !completed {
		message := strings.ToLower(strings.Join(diagnostics[max(0, len(diagnostics)-10):], " ") + " " + stderr[max(0, len(stderr)-5000):])
		switch {
		case quotaError.MatchString(message):
			return nil, commandStatus{11, "Codexの利用上限に達しました。収集データは未処理のまま保持します。"}
		case authError.MatchString(message):
			return nil, commandStatus{10, "Codexの認証エラーです。ChatGPTで再ログイン後に同じデータを処理できます。"}
		case strings.Contains(message, "operation not permitted") || strings.Contains(message, "permission denied"):
			return nil, errors.New("Codex CLIを実行するためのローカル権限を確認してください。収集データは未処理のまま保持します。")
		default:
			return nil, errors.New("Codexが処理を完了できませんでした。接続またはCLIの状態を確認してください。")
		}
	}
	if len(evidence) == 0 {
		return nil, errors.New("Codexによる公開ページの閲覧を確認できなかったため、収集データは未処理のまま保持します。")
	}
	return evidence, nil
}
func publisherTimes(collection object, excluded []string, publisherSources map[string]bool) map[string]time.Time {
	moments := map[string]time.Time{}
	conflicts := map[string]bool{}
	for _, value := range arr(collection["sources"]) {
		s := obj(value)
		if !publisherSources[str(s["id"])] {
			continue
		}
		for _, raw := range arr(s["candidates"]) {
			c := obj(raw)
			if str(c["date_kind"]) != "published" {
				continue
			}
			address := evidenceURL(str(c["url"]), excluded)
			published, err := parseMoment(str(c["source_datetime"]))
			if address == "" || err != nil || published.dateOnly {
				continue
			}
			if t, found := moments[address]; found && !t.Equal(published.Time) {
				conflicts[address] = true
			}
			moments[address] = published.In(jst)
		}
	}
	for address := range conflicts {
		delete(moments, address)
	}
	return moments
}
func filterVerified(verified, collection object, evidence map[string]bool, excluded []string, publisherSources map[string]bool) (object, error) {
	rows := arr(verified["stories"])
	if rows == nil || len(rows) > 400 {
		return nil, errors.New("Codexの確認済み入力の形式が無効です。")
	}
	seen := func(raw any) bool { return evidence[evidenceURL(str(obj(raw)["url"]), excluded)] }
	dates := publisherTimes(collection, excluded, publisherSources)
	stories := []any{}
	for _, raw := range rows {
		row := obj(raw)
		if !seen(row["primary"]) || (str(row["kind"]) != "new" && !seen(row["event_source"])) {
			continue
		}
		var supporting []any
		if value, found := row["supporting"]; found {
			supporting = arr(value)
			if supporting == nil {
				return nil, errors.New("Codexの確認済み入力の形式が無効です。")
			}
		}
		row = maps.Clone(row)
		if precise, ok := dates[evidenceURL(str(obj(row["primary"])["url"]), excluded)]; ok {
			published, zone, err := itemTime(row, "published")
			if err != nil {
				return nil, err
			}
			earliest, latest := published.bounds(zone)
			if published.dateOnly && !precise.Before(earliest) && precise.Before(latest) {
				row["published"], row["published_zone"] = dateTime(precise), nil
			}
		}
		valid := []any{}
		for _, link := range supporting {
			if seen(link) {
				valid = append(valid, link)
			}
		}
		row["supporting"] = valid
		stories = append(stories, row)
	}
	checked := []any{}
	for _, raw := range arr(collection["sources"]) {
		s := obj(raw)
		if evidence[evidenceURL(str(s["web_url"]), excluded)] || slices.ContainsFunc(arr(s["candidates"]), seen) {
			checked = append(checked, s["id"])
		}
	}
	if len(checked) == 0 && len(stories) == 0 {
		return nil, errors.New("収集対象または記事の一次出典を確認できませんでした。収集データは未処理のまま保持します。")
	}
	return object{"stories": stories, "web_checked": checked}, nil
}
func verifyWithCodex(root string, cfg settings, sources []source, collection object) (object, error) {
	executable, err := exec.LookPath("codex")
	if err != nil {
		return nil, errors.New("PATH上にCodex CLIが見つかりません。")
	}
	directory, err := os.MkdirTemp("", "tech-news-codex-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(directory)
	var overrides []string
	if store := cfg.Automation.AuthStore; store != nil {
		overrides = []string{"-c", `cli_auth_credentials_store="` + *store + `"`}
	}
	env := codexEnvironment()
	out, stderr, err := codexCommand(executable, directory, env, append(slices.Clone(overrides), "login", "status"), "", 25*time.Second)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, commandStatus{10, "Codexの認証状態の確認がタイムアウトしました。"}
	}
	if err != nil || !chatGPTLogin.MatchString(out+stderr) {
		return nil, commandStatus{10, authMessage}
	}
	prompt, err := makePrompt(root, cfg, collection)
	if err != nil {
		return nil, err
	}
	output := filepath.Join(directory, "verified.json")
	schema := filepath.Join(root, "config/verified-schema.json")
	args := []string{"--ask-for-approval", "never", "--search", "exec", "--sandbox", "read-only", "--ignore-user-config", "--skip-git-repo-check",
		"--ephemeral", "--json", "--output-schema", schema, "-o", output}
	args = append(args, overrides...)
	for _, feature := range codexFeatures {
		args = append(args, "--disable", feature)
	}
	args = append(args, "-")
	out, stderr, err = codexCommand(executable, directory, env, args, prompt, time.Duration(cfg.Automation.CodexTimeout)*time.Second)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errors.New("Codexの実行がタイムアウトしました。収集データは未処理のまま保持します。")
	}
	evidence, err := checkCodexRun(out, stderr, err, cfg.Excluded)
	if err != nil {
		return nil, err
	}
	var verified object
	if err = readJSON(output, &verified); err != nil {
		return nil, fmt.Errorf("Codexから確認済みJSONを取得できませんでした: %w", err)
	}
	publishers := map[string]bool{}
	for _, s := range sources {
		if s.Publisher != nil && *s.Publisher {
			publishers[s.ID] = true
		}
	}
	return filterVerified(verified, collection, evidence, cfg.Excluded, publishers)
}

type batchState struct {
	Completed []string          `json:"completed"`
	RetryAt   *string           `json:"retry_at"`
	Pending   map[string]string `json:"pending"`
}
type batchResult struct {
	report, narration string
	created           bool
}

func publishedBatches(root string) (map[string]string, error) {
	directory, err := dir(filepath.Join(root, "reports"), false, 0)
	if err != nil {
		return nil, err
	}
	files, err := existingFiles(directory, "", reportPattern)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, path := range files {
		data, err := readText(path)
		if err != nil {
			return nil, err
		}
		footer := linesOf(strings.TrimSpace(string(data)))
		if len(footer) >= 2 && historyLine.MatchString(footer[len(footer)-1]) {
			if match := batchLine.FindStringSubmatch(footer[len(footer)-2]); len(match) > 1 {
				result[match[1]] = path
			}
		}
	}
	return result, nil
}
func loadBatchState(path string) (batchState, error) {
	data, err := readText(path)
	if os.IsNotExist(err) {
		return batchState{Completed: []string{}, Pending: map[string]string{}}, nil
	}
	var state batchState
	if err != nil {
		return state, err
	}
	var before object
	if decode(data, &before) != nil || before["completed"] == nil || before["pending"] == nil {
		return state, errors.New("バッチの状態ファイルが無効です。")
	}
	if _, found := before["retry_at"]; !found {
		return state, errors.New("バッチの状態ファイルが無効です。")
	}
	if err = decode(data, &state); err != nil || state.Completed == nil || state.Pending == nil {
		return state, errors.New("バッチの状態ファイルが無効です。")
	}
	for _, id := range state.Completed {
		if !digestPattern.MatchString(id) {
			return state, errors.New("バッチの状態ファイルが無効です。")
		}
	}
	for id, at := range state.Pending {
		m, err := parseMoment(at)
		if !digestPattern.MatchString(id) || err != nil || m.dateOnly {
			return state, errors.New("バッチの状態ファイルが無効です。")
		}
	}
	if state.RetryAt != nil {
		m, err := parseMoment(*state.RetryAt)
		if err != nil || m.dateOnly {
			return state, errors.New("バッチの状態ファイルが無効です。")
		}
	}
	return state, nil
}
func saveBatchState(path string, state batchState) error {
	data, err := jsonBytes(state)
	if err != nil {
		return err
	}
	return atomicWrite(path, data, true)
}
func afterNow(raw string, now time.Time) bool {
	m, err := parseMoment(raw)
	return err == nil && m.After(now)
}
func generateBatch(root string, cfg settings, sources []source, now time.Time, schedule string, stderr io.Writer) (batchResult, error) {
	work, err := dir(filepath.Join(root, ".work"), true, 0755)
	if err != nil {
		return batchResult{}, err
	}
	lease, err := lock(filepath.Join(work, "local-batch.lock"), true)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return batchResult{}, errors.New("別のニュース作成バッチが実行中です。")
	}
	if err != nil {
		return batchResult{}, err
	}
	defer lease.Close()
	return generateLocked(root, filepath.Join(work, "batch-state.json"), cfg, sources, now, schedule, stderr)
}
func generateLocked(root, statePath string, cfg settings, sources []source, now time.Time, schedule string, stderr io.Writer) (batchResult, error) {
	started := time.Now()
	elapsed := func() time.Time { return now.Add(time.Since(started).Truncate(time.Second)) }
	later := func(minutes int) *string {
		value := dateTime(elapsed().Add(time.Duration(minutes) * time.Minute))
		return &value
	}
	state, err := loadBatchState(statePath)
	if err != nil {
		return batchResult{}, err
	}
	if schedule != "" {
		if state.RetryAt != nil && afterNow(*state.RetryAt, now) {
			return batchResult{}, commandStatus{0, "定期生成の再試行時刻まで待機します (" + *state.RetryAt + ")。"}
		}
		due := false
		for _, at := range state.Pending {
			if !afterNow(at, now) {
				due = true
				break
			}
		}
		if state.RetryAt == nil && !due && now.Local().Format("15:04") < schedule {
			return batchResult{}, commandStatus{0, "定期生成の開始時刻まで待機します。"}
		}
	}
	reports, err := publishedBatches(root)
	if err != nil {
		return batchResult{}, err
	}
	completed := map[string]bool{}
	for _, id := range state.Completed {
		completed[id] = true
	}
	state.RetryAt = nil
	var count int
	var today, failed bool
	var result batchResult
	var terminal error
	a := cfg.Automation
	err = visitSnapshots(root, cfg, sources, now, stderr, func(id string, collection object) bool {
		_, end, _ := period(collection)
		today = today || end.Format("2006-01-02") == now.In(jst).Format("2006-01-02")
		report := reports[id]
		if (report == "" && completed[id]) || (schedule != "" && afterNow(state.Pending[id], now)) {
			return true
		}
		alreadySaved := report != ""
		narration := ""
		var err error
		if alreadySaved {
			narration, _ = latestPath(root, "narration", stem(report)+".txt", narrationPattern, "")
		}
		if narration == "" {
			count++
		}
		if report == "" {
			var verified object
			verified, err = verifyWithCodex(root, cfg, sources, collection)
			if err == nil {
				report, _, err = createReport(root, collection, verified, cfg, elapsed(), id)
			}
		}
		if err == nil && narration == "" {
			narration, err = saveNarration(root, report)
		}
		var status commandStatus
		if errors.As(err, &status) && (status.code == 10 || status.code == 11) {
			delay := a.AuthDelay
			if status.code == 11 {
				delay = a.LimitDelay
			}
			state.RetryAt = later(delay)
			terminal = errors.Join(err, saveBatchState(statePath, state))
			return false
		}
		if err != nil {
			state.Pending[id] = *later(a.Delay)
			if terminal = saveBatchState(statePath, state); terminal != nil {
				return false
			}
			fmt.Fprintln(stderr, err)
			failed = true
		} else {
			if !completed[id] {
				completed[id] = true
				state.Completed = append(state.Completed, id)
			}
			delete(state.Pending, id)
			if !alreadySaved || !result.created {
				result = batchResult{report, narration, !alreadySaved}
			}
		}
		return count < a.MaxBatches
	})
	if terminal != nil {
		return batchResult{}, terminal
	}
	if err != nil {
		var gitErr gitDataError
		if errors.As(err, &gitErr) {
			state.RetryAt = later(a.Delay)
			err = errors.Join(err, saveBatchState(statePath, state))
		}
		return batchResult{}, err
	}
	if !today && count < a.MaxBatches {
		state.RetryAt = later(a.Delay)
	}
	if err = saveBatchState(statePath, state); err != nil {
		return batchResult{}, err
	}
	if failed {
		return batchResult{}, errors.New("一部の日次データを保留しました。保存済みのレポートと原稿は利用できます。")
	}
	if result.report == "" || (!today && !result.created) {
		return batchResult{}, commandStatus{0, "処理可能な新しい日次データを待っています。"}
	}
	return result, nil
}
