package news

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

var spokenFields = map[string]string{
	"要約": "", "影響": "影響については、", "深刻度": "深刻度は、", "悪用状況": "悪用状況は、",
	"影響製品・バージョン": "影響を受ける製品は、", "対策": "対策です。",
}
var mdEscapes = regexp.MustCompile("\\\\([\\\\`*_{}\\[\\]#|])")
var promptMarkup = regexp.MustCompile(`\[\[.*?(?:\]\]|$)`)
var htmlTag = regexp.MustCompile(`<[^>]*>`)
var speechURL = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>]+`)
var voiceLocale = regexp.MustCompile(`^(.*?)\s+(ja(?:_[A-Z]{2})?)\s+#`)
var splitLines = regexp.MustCompile(`\r\n|[\n\r\x0b\x0c\x1c\x1d\x1e\x{85}\x{2028}\x{2029}]`)
var audioInvalid = errors.New("macOSから有効な音声データを取得できませんでした。実行環境と日本語音声を確認してください。")

const sayExecutable = "/usr/bin/say"
const playExecutable = "/usr/bin/afplay"

func linesOf(text string) []string {
	if text == "" {
		return nil
	}
	lines := splitLines.Split(text, -1)
	if lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}
func pronounce(value string, limit int) string {
	value = mdEscapes.ReplaceAllString(html.UnescapeString(value), "${1}")
	value = promptMarkup.ReplaceAllString(value, "")
	value = htmlTag.ReplaceAllString(value, "")
	value = speechURL.ReplaceAllString(value, "")
	value = strings.Map(func(r rune) rune {
		if strings.ContainsRune("[]`*_{}<>", r) {
			return -1
		}
		return r
	}, value)
	for _, word := range []struct{ initial, spoken string }{{"AI", "エーアイ"}, {"AWS", "エーダブリューエス"}, {"CVE", "シーブイイー"}, {"CVSS", "シーブイエスエス"}} {
		value = pronounceWord(value, word.initial, word.spoken)
	}
	result := clean(value, limit+1)
	chars := []rune(result)
	if len(chars) <= limit {
		return result
	}
	return strings.TrimSpace(string(chars[:limit])) + "…"
}
func pronounceWord(value, initial, spoken string) string {
	var output strings.Builder
	cursor := 0
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
	for {
		index := strings.Index(value[cursor:], initial)
		if index < 0 {
			output.WriteString(value[cursor:])
			break
		}
		index += cursor
		end := index + len(initial)
		left, _ := utf8.DecodeLastRuneInString(value[:index])
		right, _ := utf8.DecodeRuneInString(value[end:])
		output.WriteString(value[cursor:index])
		if !word(left) && !word(right) {
			output.WriteString(spoken)
		} else {
			output.WriteString(initial)
		}
		cursor = end
	}
	return output.String()
}
func buildScript(document string) (string, error) {
	body, footer := splitReport(document)
	lines := linesOf(body)
	if len(lines) == 0 || lines[0] != "# ITニュースレポート" || strings.HasPrefix(footer, editedReportMarker) {
		return readEditedMarkdown(lines)
	}
	parts := []string{"こんにちは。テクノロジーニュースをお伝えします。"}
	var active, inStory bool
	count := 0
	for _, line := range lines[1:] {
		switch {
		case strings.HasPrefix(line, "## "):
			section := line[3:]
			active, inStory = false, false
			for _, label := range categories {
				active = active || section == label
			}
			if active {
				parts = append(parts, "続いて、"+pronounce(section, 50)+"です。")
			}
		case active && strings.HasPrefix(line, "### "):
			title := pronounce(line[4:], 150)
			inStory = title != ""
			if inStory {
				parts = append(parts, title+"。")
				count++
			}
		case inStory && strings.HasPrefix(line, "- "):
			key, value, found := strings.Cut(line[2:], "　")
			if lead, ok := spokenFields[key]; found && ok {
				if text := pronounce(value, 450); text != "" {
					parts = append(parts, lead+strings.TrimRight(text, "。")+"。")
				}
			}
		}
	}
	if count == 0 {
		parts = append(parts, "このレポートに掲載されたニュースはありません。確認できた情報源は、レポートの取得状況をご覧ください。")
	}
	parts = append(parts, "以上、テクノロジーニュースでした。")
	return strings.Join(parts, "\n\n") + "\n", nil
}

// Edited reports can have arbitrary headings and prose. Keep the structured
// narration for generated reports and pronounce the edited body as written.
func readEditedMarkdown(lines []string) (string, error) {
	var paragraphs []string
	var fence byte
	inComment := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if inComment {
			_, line, inComment = strings.Cut(line, "-->")
			inComment = !inComment
			if inComment {
				continue
			}
		}
		if before, after, found := strings.Cut(line, "<!--"); found {
			_, after, closed := strings.Cut(after, "-->")
			line = before + after
			inComment = !closed
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == 0 {
				fence = line[0]
			} else if fence == line[0] {
				fence = 0
			}
			continue
		}
		if fence != 0 {
			continue
		}
		line = strings.TrimLeft(line, "#>+-* ")
		if text := pronounce(line, 600); text != "" {
			paragraphs = append(paragraphs, text)
		}
	}
	if len(paragraphs) == 0 {
		return "", errors.New("読み上げ可能な本文がありません。")
	}
	return strings.Join(paragraphs, "\n\n") + "\n", nil
}
func saveNarration(root, report string) (string, error) {
	directory, err := dir(filepath.Join(root, "narration"), true, 0755)
	if err != nil {
		return "", err
	}
	path := filepath.Join(directory, stem(report)+".txt")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("原稿の保存先がファイルではありません。")
		}
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	data, err := readText(report)
	if err != nil {
		return "", err
	}
	script, err := buildScript(string(data))
	if err != nil {
		return "", err
	}
	if err = atomicWrite(path, []byte(script), false); os.IsExist(err) {
		return directFile(directory, filepath.Base(path), narrationPattern)
	} else if err != nil {
		return "", err
	}
	return path, nil
}
func readScript(root, target string, latestNarration bool) (string, string, error) {
	switch {
	case latestNarration || strings.HasSuffix(target, ".txt"):
		path, err := latestPath(root, "narration", target, narrationPattern, "")
		if err != nil {
			return "", "", err
		}
		if path == "" {
			return "", "", errors.New("生成済みの読み上げ原稿がありません。")
		}
		data, err := readText(path)
		if err != nil {
			return "", "", err
		}
		lines := linesOf(string(data))
		for i, line := range lines {
			lines[i] = pronounce(line, 600)
		}
		script := strings.Join(lines, "\n") + "\n"
		if strings.TrimSpace(script) == "" {
			return "", "", errors.New("読み上げ原稿に有効なテキストがありません。")
		}
		return path, script, nil
	default:
		report, err := latestPath(root, "reports", target, reportPattern, "")
		if target == "" {
			narration, nErr := latestPath(root, "narration", "", narrationPattern, "")
			if nErr == nil && narration != "" && (report == "" || stem(narration) > stem(report)) {
				return readScript(root, filepath.Base(narration), false)
			}
		}
		if err != nil {
			return "", "", err
		}
		if report == "" {
			return "", "", errors.New("読み上げ可能なレポートがありません。先に tech-news-report を実行してください。")
		}
		data, err := readText(report)
		if err != nil {
			return "", "", err
		}
		text, err := buildScript(string(data))
		return report, text, err
	}
}
func validAudio(path string) bool {
	file, err := openRegular(path, unix.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false
	}
	var form [12]byte
	if _, err = io.ReadFull(file, form[:]); err != nil || string(form[:4]) != "FORM" ||
		(string(form[8:]) != "AIFF" && string(form[8:]) != "AIFC") {
		return false
	}
	end := min(info.Size(), int64(binary.BigEndian.Uint32(form[4:8]))+8)
	var frames uint32
	var sound bool
	for pos := int64(12); pos+8 <= end; {
		var header [8]byte
		if _, err = file.ReadAt(header[:], pos); err != nil {
			return false
		}
		length := int64(binary.BigEndian.Uint32(header[4:]))
		start := pos + 8
		if start+length > end {
			return false
		}
		var data [6]byte
		switch string(header[:4]) {
		case "COMM":
			if length >= 18 {
				if _, err = file.ReadAt(data[:], start); err != nil {
					return false
				}
				frames = binary.BigEndian.Uint32(data[2:])
			}
		case "SSND":
			if length >= 8 {
				if _, err = file.ReadAt(data[:4], start); err != nil {
					return false
				}
				sound = length > 8+int64(binary.BigEndian.Uint32(data[:4]))
			}
		}
		pos = start + length + length%2
	}
	return frames > 0 && sound
}
func verifyVoice(voice string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("音声の再生・保存にはmacOSが必要です。")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, sayExecutable, "-v", "?").Output()
	if err != nil {
		return err
	}
	for _, line := range linesOf(string(out)) {
		if match := voiceLocale.FindStringSubmatch(line); len(match) > 1 {
			name := strings.TrimSpace(match[1])
			base, _, _ := strings.Cut(name, " (")
			if voice == name || voice == base {
				return nil
			}
		}
	}
	return errors.New("指定された日本語音声が見つかりません。システム設定または speech.voice を確認してください。")
}
func sayArgs(voice string, rate int, draft string) []string {
	return []string{"-v", voice, "-r", strconv.Itoa(rate), "-f", "-", "-o", draft}
}
func saveAudio(root, script, voice string, rate int, name string) (string, error) {
	directory, err := dir(filepath.Join(root, "audio"), true, 0755)
	if err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(directory, ".speech-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	draft := filepath.Join(work, "speech.aiff")
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sayExecutable, sayArgs(voice, rate, draft)...)
	cmd.Stdin = strings.NewReader(script)
	if err = cmd.Run(); err != nil {
		return "", err
	}
	if !validAudio(draft) {
		return "", audioInvalid
	}
	for i := range 1000 {
		suffix := ""
		if i > 0 {
			suffix = fmt.Sprintf("_%03d", i)
		}
		path := filepath.Join(directory, name+suffix+".aiff")
		if err = os.Link(draft, path); err == nil {
			return path, nil
		} else if !os.IsExist(err) {
			return "", err
		}
	}
	return "", errors.New("同名の音声ファイルが多すぎます。")
}

func playbackDir(root string) (string, error) {
	work, err := dir(filepath.Join(root, ".work"), true, 0755)
	if err != nil {
		return "", err
	}
	path, err := dir(filepath.Join(work, "playback"), true, 0700)
	if err != nil {
		return "", err
	}
	var info unix.Stat_t
	if err = unix.Lstat(path, &info); err != nil {
		return "", err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Uid != uint32(os.Getuid()) || info.Mode&0077 != 0 {
		return "", errors.New("読み上げの管理ディレクトリは自分だけがアクセスできるディレクトリにしてください。")
	}
	return path, nil
}
func removeIfPresent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
func startPlayback(root, script, voice string, rate int) error {
	path, err := playbackDir(root)
	if err != nil {
		return err
	}
	command, err := lock(filepath.Join(path, "commands.lock"), false)
	if err != nil {
		return err
	}
	defer command.Close()
	lease, err := lock(filepath.Join(path, "active.lock"), true)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("すでにニュースを読み上げています。停止するには tech-news-stop を実行してください。")
	}
	if err != nil {
		return err
	}
	defer lease.Close()
	if err = removeIfPresent(filepath.Join(path, "stop")); err != nil {
		return err
	}
	if err = removeIfPresent(filepath.Join(path, "speech.aiff")); err != nil {
		return err
	}
	input, err := os.CreateTemp(path, ".script-")
	if err != nil {
		return err
	}
	defer input.Close()
	if err = os.Remove(input.Name()); err != nil {
		return err
	}
	if _, err = input.WriteString(script); err != nil {
		return err
	}
	if _, err = input.Seek(0, io.SeekStart); err != nil {
		return err
	}
	log, err := openRegular(filepath.Join(path, "error.log"), unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, "__playback", voice, strconv.Itoa(rate))
	cmd.Dir = root
	cmd.Stdin = input
	cmd.Stderr = log
	cmd.ExtraFiles = []*os.File{lease}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
func playbackActive(path string) (bool, error) {
	lease, err := lock(filepath.Join(path, "active.lock"), true)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lease.Close()
}
func stopPlayback(root string) (bool, error) {
	path, err := playbackDir(root)
	if err != nil {
		return false, err
	}
	command, err := lock(filepath.Join(path, "commands.lock"), false)
	if err != nil {
		return false, err
	}
	defer command.Close()
	active, err := playbackActive(path)
	if err != nil {
		return false, err
	}
	request := filepath.Join(path, "stop")
	if !active {
		return false, removeIfPresent(request)
	}
	if err = atomicWrite(request, nil, true); err != nil {
		return false, err
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		active, err = playbackActive(path)
		if err != nil {
			return false, err
		}
		if !active {
			return true, removeIfPresent(request)
		}
		if time.Now().After(deadline) {
			return false, errors.New("読み上げの停止を確認できませんでした。.work/playback/error.log を確認してください。")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func stopRequested(path string) bool { _, err := os.Lstat(path); return err == nil }
func playChild(executable string, args []string, request string, lease *os.File, input *os.File) (bool, error) {
	if stopRequested(request) {
		return false, nil
	}
	cmd := exec.Command(executable, args...)
	cmd.Stdin = input
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{lease}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(900 * time.Second)
	defer timeout.Stop()
	var result error
	for {
		select {
		case err := <-done:
			return err == nil, err
		case <-tick.C:
			if !stopRequested(request) {
				continue
			}
		case <-timeout.C:
			result = fmt.Errorf("%s がタイムアウトしました。", filepath.Base(executable))
		}
		_ = cmd.Process.Signal(unix.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return false, result
	}
}
func playbackWorker(root, voice string, rate int) error {
	if runtime.GOOS != "darwin" {
		return errors.New("音声の再生・保存にはmacOSが必要です。")
	}
	lease := os.NewFile(3, "active.lock")
	if lease == nil {
		return errors.New("再生用のロックがありません。")
	}
	defer lease.Close()
	path, err := playbackDir(root)
	if err != nil {
		return err
	}
	openInfo, err := lease.Stat()
	pathInfo, pathErr := os.Lstat(filepath.Join(path, "active.lock"))
	if err != nil || pathErr != nil || !os.SameFile(openInfo, pathInfo) || !openInfo.Mode().IsRegular() {
		return errors.New("再生用のロックがありません。")
	}
	var active bool
	active, err = playbackActive(path)
	if err != nil || !active {
		return errors.New("再生用のロックがありません。")
	}
	request, draft := filepath.Join(path, "stop"), filepath.Join(path, "speech.aiff")
	defer removeIfPresent(draft)
	defer removeIfPresent(request)
	completed, err := playChild(sayExecutable, sayArgs(voice, rate, draft), request, lease, os.Stdin)
	if err != nil || !completed {
		return err
	}
	if !validAudio(draft) {
		return audioInvalid
	}
	_, err = playChild(playExecutable, []string{draft}, request, lease, nil)
	return err
}
