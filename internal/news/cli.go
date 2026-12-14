package news

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type invocation struct {
	command, target, collection, verified, input, output, summary, schedule string
	hours, hour, minute                                                     int
	sources                                                                 []string
	explicitHours, latest, script, save                                     bool
}

var schedulePattern = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)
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
	{"launch-agent", "登録せずmacOS用LaunchAgent設定を出力"},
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
		flags.StringVar(&call.schedule, "scheduled-after", "", "定期実行の開始時刻（Macのローカル時刻 HH:MM）")
	case "launch-agent":
		flags.IntVar(&call.hour, "hour", -1, "開始時刻の時（0〜23）")
		flags.IntVar(&call.minute, "minute", -1, "開始時刻の分（0〜59）")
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
		if seen["scheduled-after"] && !schedulePattern.MatchString(call.schedule) {
			return call, errors.New("定期実行の時刻を HH:MM で指定してください。")
		}
	case "launch-agent":
		if !seen["hour"] || !seen["minute"] {
			return call, commandStatus{2, "--hour と --minute を指定してください。"}
		}
	}
	return call, nil
}

// Run executes the CLI from the repository root, as used by Skills and launchd.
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
		fmt.Fprintln(stdout, cfg.Automation.Branch)
		return nil
	case "launch-agent":
		plist, err := launchAgent(root, call.hour, call.minute, cfg.Automation)
		if err == nil {
			_, err = stdout.Write(plist)
		}
		return err
	}
	sources, err := loadSources(root, cfg)
	if err != nil {
		return err
	}
	switch call.command {
	case "collect-batch", "save-batch":
		return call.saveDaily(sources, cfg, now, stdout, stderr)
	case "generate-batch":
		result, err := generateBatch(root, cfg, sources, now, call.schedule, stderr)
		if err != nil {
			return err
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
	path, count, err := createReport(root, collection, verified, cfg, now, "")
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "reports/%s (%d 件)\n", filepath.Base(path), count)
	return nil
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

func launchAgent(root string, hour, minute int, cfg automation) ([]byte, error) {
	if !between(hour, 0, 23) || !between(minute, 0, 59) {
		return nil, errors.New("hour と minute の範囲を確認してください。")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		return nil, errors.New("PATH上のCodex CLIを確認してください。")
	}
	codex, err = filepath.Abs(codex)
	if err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	work, err := dir(filepath.Join(root, ".work"), true, 0755)
	if err != nil {
		return nil, err
	}
	path := []string{filepath.Dir(codex)}
	for _, p := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		if !slices.Contains(path, p) {
			path = append(path, p)
		}
	}
	var document bytes.Buffer
	document.WriteString(xml.Header)
	document.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	document.WriteString(`<plist version="1.0"><dict>` + "\n")
	value := func(tag, text string) {
		fmt.Fprintf(&document, "<%s>", tag)
		_ = xml.EscapeText(&document, []byte(text))
		fmt.Fprintf(&document, "</%s>\n", tag)
	}
	entry := func(key, text string) { value("key", key); value("string", text) }
	integer := func(key string, n int) { value("key", key); value("integer", strconv.Itoa(n)) }
	entry("Label", "local.tech-news-kit.generate")
	value("key", "ProgramArguments")
	document.WriteString("<array>\n")
	for _, arg := range []string{executable, "generate-batch", "--scheduled-after", fmt.Sprintf("%02d:%02d", hour, minute)} {
		value("string", arg)
	}
	document.WriteString("</array>\n")
	entry("WorkingDirectory", root)
	value("key", "EnvironmentVariables")
	document.WriteString("<dict>\n")
	entry("PATH", strings.Join(path, string(os.PathListSeparator)))
	document.WriteString("</dict>\n")
	value("key", "StartCalendarInterval")
	document.WriteString("<dict>\n")
	integer("Hour", hour)
	integer("Minute", minute)
	document.WriteString("</dict>\n")
	integer("StartInterval", cfg.Delay*60)
	entry("StandardOutPath", filepath.Join(work, "news-batch.out.log"))
	entry("StandardErrorPath", filepath.Join(work, "news-batch.err.log"))
	document.WriteString("</dict></plist>\n")
	return document.Bytes(), nil
}
