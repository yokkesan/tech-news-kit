package news

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type invocation struct {
	command, target, collection, verified, input, output, summary, day, base, tree string
	hours, hour, port                                                              int
	sources                                                                        []string
	explicitHours, latest, script, save, reportsOnly, resultJSON                   bool
}

var commandHelp = []struct{ name, help string }{
	{"collect", "情報源から候補と取得状況を収集"},
	{"report", "一次情報を確認した記事からレポートを保存"},
	{"view", "保存済みレポートを標準出力に表示"},
	{"read", "指定のレポート、または最新のレポートを読み上げ"},
	{"stop", "このワークスペースで実行中のニュース読み上げを停止"},
	{"collect-batch", "GitHub保存用の日次データを作成"},
	{"save-batch", "受け渡しデータを検証して日次JSONに保存"},
	{"data-branch", "設定された収集データブランチの名前を表示"},
	{"generate-batch", "収集データからレポートと読み上げ原稿を作成"},
	{"web", "ローカルWebエディターを起動"},
	{"sync", "実行ブランチへ main と他の利用者の変更を取り込み、保留分をpush"},
	{"validate-report-merge", "レポートのみのGit差分を検証"},
}

func commandsUsage(out io.Writer) {
	fmt.Fprintln(out, "使い方: tech-news <コマンド> [オプション]")
	for _, cmd := range commandHelp {
		fmt.Fprintf(out, "  %-16s %s\n", cmd.name, cmd.help)
	}
}
func parseInvocation(args []string, stdout, stderr io.Writer) (invocation, error) {
	var call invocation
	if len(args) == 0 {
		commandsUsage(stderr)
		return call, commandStatus{2, "コマンドを指定してください。"}
	}
	if slices.Contains([]string{"-h", "--help"}, args[0]) {
		commandsUsage(stdout)
		return call, flag.ErrHelp
	}
	call.command = args[0]
	if call.command == "__playback" {
		if len(args) != 3 {
			return call, commandStatus{2, "再生引数が無効です。"}
		}
		call.target = args[1]
		rate, err := strconv.Atoi(args[2])
		if err != nil || !between(rate, 90, 360) {
			return call, commandStatus{2, "再生引数が無効です。"}
		}
		call.hour = rate
		return call, nil
	}
	var summary string
	for _, cmd := range commandHelp {
		if cmd.name == call.command {
			summary = cmd.help
			break
		}
	}
	if summary == "" {
		return call, commandStatus{2, "未登録のコマンドです。"}
	}
	flags := flag.NewFlagSet(call.command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	positional := ""
	switch call.command {
	case "collect":
		flags.IntVar(&call.hours, "hours", 0, "対象期間（JST現在からの時間数）")
		flags.Func("source", "情報源ID（複数指定可能）", func(s string) error { call.sources = append(call.sources, s); return nil })
	case "report":
		flags.StringVar(&call.collection, "collection", "", "収集結果のファイル名")
		flags.StringVar(&call.verified, "verified", "", "確認済み入力のファイル名")
	case "view":
		positional = " [生成日またはレポート名]"
	case "read":
		positional = " [レポート名または原稿名]"
		flags.BoolVar(&call.latest, "latest-narration", false, "最新の生成済み原稿を選ぶ")
		flags.BoolVar(&call.script, "script-only", false, "原稿を標準出力に表示")
		flags.BoolVar(&call.save, "save-audio", false, "audio/へAIFFを保存")
	case "collect-batch", "save-batch":
		flags.StringVar(&call.output, "output-dir", "", "日次データの出力先")
		if call.command == "save-batch" {
			flags.StringVar(&call.input, "input-dir", "", "受け渡しデータの入力先")
			flags.StringVar(&call.summary, "summary-dir", "", "収集サマリーの保存先")
		}
	case "generate-batch":
		flags.StringVar(&call.day, "date", "", "収集日（YYYY-MM-DD）")
		flags.BoolVar(&call.resultJSON, "result-json", false, "保存結果をJSONで表示")
	case "web":
		flags.IntVar(&call.port, "port", 8787, "ローカルHTTPポート")
	case "validate-report-merge":
		flags.StringVar(&call.base, "base", "", "変更前のコミットID")
		flags.StringVar(&call.tree, "tree", "", "変更後のコミットまたはツリーID")
		flags.BoolVar(&call.reportsOnly, "reports-only", false, "reports/ 内の差分だけを検証")
	}
	options := args[1:]
	if call.command == "read" {
		// The existing CLI accepts a filename before or after its boolean flags.
		var ordered, tail []string
		for i, arg := range options {
			if arg == "--" {
				tail = append(tail, options[i+1:]...)
				break
			}
			if strings.HasPrefix(arg, "-") {
				ordered = append(ordered, arg)
			} else {
				tail = append(tail, arg)
			}
		}
		options = append(append(ordered, "--"), tail...)
	}
	if err := flags.Parse(options); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stdout, "使い方: tech-news %s [オプション]%s\n%s\n", call.command, positional, summary)
			flags.SetOutput(stdout)
			flags.PrintDefaults()
			return call, flag.ErrHelp
		}
		return call, commandStatus{2, err.Error()}
	}
	seen := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	call.explicitHours = seen["hours"]
	if flags.NArg() > 1 || (flags.NArg() > 0 && positional == "") {
		return call, commandStatus{2, "引数を確認してください。"}
	}
	if flags.NArg() == 1 {
		call.target = flags.Arg(0)
	}
	if call.latest && call.target != "" {
		return call, commandStatus{2, "--latest-narration とファイル名は同時に指定できません。"}
	}
	if call.save && call.script {
		return call, commandStatus{2, "--script-only と --save-audio は同時に指定できません。"}
	}
	switch call.command {
	case "report":
		if !seen["collection"] || !seen["verified"] {
			return call, commandStatus{2, "--collection と --verified を指定してください。"}
		}
	case "collect-batch":
		if call.output == "" {
			return call, commandStatus{2, "--output-dir を指定してください。"}
		}
	case "save-batch":
		if call.input == "" || call.output == "" {
			return call, commandStatus{2, "--input-dir と --output-dir を指定してください。"}
		}
	case "generate-batch":
		if seen["date"] && !validDay(call.day) {
			return call, commandStatus{2, "収集日を YYYY-MM-DD 形式で指定してください。"}
		}
	case "web":
		if !between(call.port, 1, 65535) {
			return call, commandStatus{2, "ポートには 1〜65535 を指定してください。"}
		}
	case "validate-report-merge":
		if !commitPattern.MatchString(call.base) || !commitPattern.MatchString(call.tree) {
			return call, commandStatus{2, "変更前後のGitオブジェクトIDを指定してください。"}
		}
	}
	return call, nil
}

// Run executes the CLI from the repository root, as used by Skills and the web editor.
func Run(args []string, stdout, stderr io.Writer) int {
	call, err := parseInvocation(args, stdout, stderr)
	if err == nil {
		var root string
		root, err = os.Getwd()
		if err == nil {
			err = call.run(root, time.Now().In(jst).Truncate(time.Microsecond), stdout, stderr)
		}
	}
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	var status commandStatus
	if errors.As(err, &status) {
		out := stderr
		if status.code == 0 {
			out = stdout
		}
		if status.message != "" {
			fmt.Fprintln(out, "tech-news-kit: "+err.Error())
		}
		return status.code
	}
	fmt.Fprintln(stderr, "tech-news-kit: "+err.Error())
	return 1
}
func (call invocation) run(root string, now time.Time, stdout, stderr io.Writer) error {
	switch call.command {
	case "collect-batch", "save-batch", "data-branch", "validate-report-merge", "__playback":
		// Workflow commands run from main. A detached playback worker must finish or stop cleanly.
	default:
		if err := executionBranch(root); err != nil {
			return err
		}
	}
	switch call.command {
	case "web":
		return serveEditor(root, call.port, stdout, stderr)
	case "validate-report-merge":
		return validateReportMerge(root, call.base, call.tree, call.reportsOnly)
	case "view":
		return call.view(root, stdout)
	case "stop":
		stopped, err := stopPlayback(root)
		if err != nil {
			return err
		}
		if stopped {
			fmt.Fprintln(stdout, "ニュースの読み上げを停止しました")
		} else {
			fmt.Fprintln(stdout, "再生中のニュースはありません")
		}
		return nil
	case "__playback":
		return playbackWorker(root, call.target, call.hour)
	}
	cfg, err := loadSettings(root)
	if err != nil {
		return err
	}
	switch call.command {
	case "report":
		return call.report(root, now, cfg, stdout)
	case "read":
		return call.read(root, cfg, stdout)
	case "collect":
		return call.collect(root, now, cfg, stdout, stderr)
	}
	if err = cfg.Automation.validate(); err != nil {
		return err
	}
	switch call.command {
	case "data-branch":
		fmt.Fprintln(stdout, reportBranch)
		return nil
	case "sync":
		if err := withReportChanges(root, cfg.Automation, true, nil); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "実行専用ブランチを同期しました。")
		return nil
	}
	sources, err := loadSources(root, cfg)
	if err != nil {
		return err
	}
	switch call.command {
	case "collect-batch", "save-batch":
		return call.saveDaily(sources, cfg, now, stdout, stderr)
	case "generate-batch":
		result, err := managedBatch(root, cfg, sources, now, call.day, stderr)
		if err != nil {
			status, waiting := err.(commandStatus)
			if call.resultJSON && waiting && status.code == 0 {
				return json.NewEncoder(stdout).Encode(map[string]bool{"saved": false})
			}
			return err
		}
		if call.resultJSON {
			return json.NewEncoder(stdout).Encode(struct {
				Saved   bool   `json:"saved"`
				Created bool   `json:"created"`
				Report  string `json:"report"`
			}{true, result.created, filepath.Base(result.report)})
		}
		prefix := "処理済みデータを使用しました"
		if result.created {
			prefix = "生成しました"
		}
		fmt.Fprintf(stdout, "%s (reports/%s, narration/%s)。\n", prefix, filepath.Base(result.report), filepath.Base(result.narration))
	}
	return nil
}
func (call invocation) view(root string, stdout io.Writer) error {
	target, day := call.target, ""
	if dayPattern.MatchString(target) {
		if _, err := time.Parse("2006-01-02", target); err != nil {
			return errors.New("実在する生成日を YYYY-MM-DD 形式で指定してください。")
		}
		day, target = target, ""
	}
	path, err := latestPath(root, "reports", target, reportPattern, day)
	if err != nil {
		return err
	}
	if path == "" {
		prefix := ""
		if day != "" {
			prefix = day + " の"
		}
		return errors.New(prefix + "保存済みレポートがありません。")
	}
	data, err := readText(path)
	if err != nil {
		return err
	}
	_, err = stdout.Write(data)
	return err
}
func (call invocation) read(root string, cfg settings, stdout io.Writer) error {
	path, script, err := readScript(root, call.target, call.latest)
	if err != nil {
		return err
	}
	if call.script {
		_, err = io.WriteString(stdout, script)
		return err
	}
	if err = verifyVoice(cfg.Speech.Voice); err != nil {
		return err
	}
	if call.save {
		saved, err := saveAudio(root, script, cfg.Speech.Voice, cfg.Speech.Rate, stem(path))
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "audio/%s\n", filepath.Base(saved))
		return nil
	}
	if err = startPlayback(root, script, cfg.Speech.Voice, cfg.Speech.Rate); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "読み上げを開始しました (%s/%s)。\n", filepath.Base(filepath.Dir(path)), filepath.Base(path))
	return nil
}
func (call invocation) report(root string, now time.Time, cfg settings, stdout io.Writer) error {
	workspace, err := dir(filepath.Join(root, ".work"), false, 0)
	if err != nil {
		return err
	}
	collectionPath, err := directFile(workspace, call.collection, workPattern)
	if err != nil {
		return err
	}
	verifiedPath, err := directFile(workspace, call.verified, workPattern)
	if err != nil {
		return err
	}
	var collection, verified object
	if err = readJSON(collectionPath, &collection); err != nil {
		return err
	}
	if err = readJSON(verifiedPath, &verified); err != nil {
		return err
	}
	input, err := jsonBytes(object{"collection": collection, "verified": verified})
	if err != nil {
		return err
	}
	identity := sha(append([]byte("manual-report\x00"), input...))
	return withReportChanges(root, cfg.Automation, false, func(queue func(string) error) error {
		saved, err := publishedBatches(root)
		if err != nil {
			return err
		}
		if path := saved[identity]; path != "" {
			fmt.Fprintf(stdout, "同じ入力の保存済みレポートを使用しました (reports/%s)。\n", filepath.Base(path))
			return nil
		}
		path, count, err := createReport(root, collection, verified, cfg, now, identity)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "reports/%s (%d 件)\n", filepath.Base(path), count)
		return queue(path)
	})
}
func (call invocation) collect(root string, now time.Time, cfg settings, stdout, stderr io.Writer) error {
	hours := cfg.Hours
	if call.explicitHours {
		hours = call.hours
	}
	if !between(hours, 1, 720) {
		return errors.New("hours は 1～720 の整数を指定してください。")
	}
	sources, err := loadSources(root, cfg)
	if err != nil {
		return err
	}
	sources = enabledSources(sources)
	if len(call.sources) > 0 {
		for _, id := range call.sources {
			if !slices.ContainsFunc(sources, func(s source) bool { return s.ID == id }) {
				return errors.New("未登録または無効な情報源が指定されています。")
			}
		}
		sources = slices.DeleteFunc(sources, func(s source) bool { return !slices.Contains(call.sources, s.ID) })
	}
	if len(sources) == 0 {
		return errors.New("有効な情報源がありません。")
	}
	work, err := dir(filepath.Join(root, ".work"), true, 0755)
	if err != nil {
		return err
	}
	result := collectAll(sources, cfg, now, hours)
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	name := "collect-" + hex.EncodeToString(random[:]) + ".json"
	data, err := jsonBytes(result)
	if err != nil {
		return err
	}
	if err = atomicWrite(filepath.Join(work, name), data, false); err != nil {
		return err
	}
	fmt.Fprintf(stdout, ".work/%s\n", name)
	for _, raw := range arr(result["sources"]) {
		row := obj(raw)
		fmt.Fprintf(stderr, "%s\t%s\t%d\t%s\n", row["id"], row["status"], len(arr(row["candidates"])), row["detail"])
	}
	return nil
}
func (call invocation) saveDaily(sources []source, cfg settings, now time.Time, stdout, stderr io.Writer) error {
	var attempt object
	var err error
	if call.command == "collect-batch" {
		if len(enabledSources(sources)) == 0 {
			return errors.New("有効な情報源がありません。")
		}
		attempt, err = newAttempt(collectAll(sources, cfg, now, cfg.Hours), sources, cfg, now)
	} else {
		attempt, err = readHandoff(call.input, sources, cfg, now)
	}
	if err != nil {
		return err
	}
	name, healthy, err := storeDaily(call.output, call.summary, attempt, sources, cfg, stderr)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, name)
	if !healthy {
		message := ""
		if call.command == "collect-batch" {
			message = "全情報源で取得できませんでした。日次JSONに今回の取得状況を保存しました。"
		}
		return commandStatus{3, message}
	}
	return nil
}
