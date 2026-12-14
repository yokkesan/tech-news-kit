package news

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const maxInput = 8 << 20

var jst = tokyoLocation()

func tokyoLocation() *time.Location {
	location, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		panic(err) // The binary includes the standard library's timezone database.
	}
	return location
}

var hostPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var sourcePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,49}$`)
var reportPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}_[0-9]{6}(?:_[0-9]{3})?\.md$`)
var narrationPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}_[0-9]{6}(?:_[0-9]{3})?\.txt$`)
var workPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}\.json$`)
var dayPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var categories = map[string]string{"security": "セキュリティ・脆弱性", "ai": "AI", "tech": "IT技術・トレンド"}
var categoryOrder = []string{"security", "ai", "tech"}
var levels = map[string]int{"low": 1, "medium": 2, "high": 3}
var exclusions = []string{"qiita.com", "zenn.dev"}

type object = map[string]any

type settings struct {
	Timezone   string   `json:"timezone"`
	Hours      int      `json:"lookback_hours"`
	Stories    int      `json:"max_stories"`
	Importance string   `json:"minimum_importance"`
	Excluded   []string `json:"excluded_domains"`
	Requests   struct {
		Timeout int   `json:"timeout_seconds"`
		Bytes   int64 `json:"max_bytes"`
		Workers int   `json:"workers"`
	} `json:"requests"`
	Speech struct {
		Voice string `json:"voice"`
		Rate  int    `json:"rate"`
	} `json:"speech"`
	Automation automation `json:"automation"`
}

type automation struct {
	Remote         string  `json:"git_remote"`
	Branch         string  `json:"data_branch"`
	MaxAge         *int    `json:"max_data_age_hours"`
	MaxBatches     int     `json:"max_batches_per_run"`
	Delay          int     `json:"delay_retry_minutes"`
	AuthDelay      int     `json:"auth_retry_minutes"`
	LimitDelay     int     `json:"limit_retry_minutes"`
	CandidateLimit int     `json:"candidate_limit"`
	GitTimeout     int     `json:"git_timeout_seconds"`
	CodexTimeout   int     `json:"codex_timeout_seconds"`
	AuthStore      *string `json:"codex_auth_store"`
}

func between(value, low, high int) bool { return value >= low && value <= high }

func loadSettings(root string) (settings, error) {
	var cfg settings
	err := readJSON(filepath.Join(root, "config/settings.json"), &cfg)
	if err != nil {
		return cfg, err
	}
	if cfg.Timezone != "Asia/Tokyo" || levels[cfg.Importance] < 2 ||
		!between(cfg.Hours, 1, 720) || !between(cfg.Stories, 1, 50) ||
		!between(cfg.Requests.Timeout, 1, 30) || cfg.Requests.Bytes < 1024 || cfg.Requests.Bytes > 20_971_520 ||
		!between(cfg.Requests.Workers, 1, 12) || !between(cfg.Speech.Rate, 90, 360) ||
		!between(utf8.RuneCountInString(cfg.Speech.Voice), 1, 100) || cfg.Excluded == nil {
		return cfg, errors.New("settings.json の設定項目を確認してください。")
	}
	for _, domain := range cfg.Excluded {
		if !validHost(domain) {
			return cfg, errors.New("excluded_domains に小文字のドメインを指定してください。")
		}
	}
	cfg.Excluded = append(cfg.Excluded, exclusions...)
	return cfg, nil
}

func validHost(host string) bool { return len(host) <= 253 && hostPattern.MatchString(host) }

func safeURL(raw string, excluded, allowed []string) (*url.URL, error) {
	if !between(utf8.RuneCountInString(raw), 1, 2048) || strings.ContainsAny(raw, "\\<>\"`") ||
		strings.IndexFunc(raw, func(r rune) bool { return r < 33 || r == 127 }) >= 0 {
		return nil, errors.New("URLの形式が無効です。")
	}
	link, err := url.Parse(raw)
	if err != nil || link.Scheme != "https" || link.User != nil || link.Opaque != "" ||
		!validHost(strings.ToLower(link.Hostname())) || (link.Port() != "" && link.Port() != "443") {
		return nil, errors.New("公開HTTPS URLを指定してください。")
	}
	host := strings.ToLower(link.Hostname())
	for _, domain := range excluded {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return nil, errors.New("除外ドメインです。")
		}
	}
	if allowed != nil && !slices.Contains(allowed, host) {
		return nil, errors.New("許可されていない取得先です。")
	}
	if link.Path == "" {
		link.Path = "/"
	}
	link.Fragment, link.RawFragment = "", ""
	link.Host = host
	return link, nil
}

// IsGlobalUnicast also includes private and documentation space.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs) ||
			!unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z) {
			return -1
		}
		return r
	}, s)
	runes := []rune(strings.Join(strings.Fields(s), " "))
	return strings.TrimSpace(string(runes[:min(len(runes), limit)]))
}

func str(value any) string   { result, _ := value.(string); return result }
func arr(value any) []any    { result, _ := value.([]any); return result }
func obj(value any) object   { result, _ := value.(map[string]any); return result }
func boolean(value any) bool { result, _ := value.(bool); return result }
func first(values ...string) string {
	for _, val := range values {
		if val != "" {
			return val
		}
	}
	return ""
}
func number(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, e := v.Float64()
		return n, e == nil
	case float64:
		return v, true
	case int:
		return float64(v), true
	default:
		return 0, false
	}
}
func integerValue(value any) (int64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, e := v.Int64()
		return n, e == nil
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

func decode(data []byte, dst any) error {
	if !jsontext.Value(data).IsValid() {
		return errors.New("JSON形式のエラー。重複キーや不正な文字がないか確認してください。")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(dst)
}
func jsonBytes(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(canonicalNumbers(value)); err != nil {
		return nil, err
	}
	return pythonUnicodeEscapes(buffer.Bytes()), nil
}

func canonicalNumbers(value any) any {
	switch node := value.(type) {
	case map[string]any:
		if node == nil {
			return node
		}
		result := make(object, len(node))
		for key, child := range node {
			result[key] = canonicalNumbers(child)
		}
		return result
	case []any:
		if node == nil {
			return node
		}
		result := make([]any, len(node))
		for index, child := range node {
			result[index] = canonicalNumbers(child)
		}
		return result
	case json.Number:
		if node == "-0" {
			return json.Number("0")
		}
		if strings.ContainsAny(string(node), ".eE") {
			if n, err := node.Float64(); err == nil {
				scientific := strconv.FormatFloat(n, 'e', -1, 64)
				_, exponent, _ := strings.Cut(scientific, "e")
				power, _ := strconv.Atoi(exponent)
				if power < -4 || power >= 16 {
					return json.Number(scientific)
				}
				decimal := strconv.FormatFloat(n, 'f', -1, 64)
				if !strings.Contains(decimal, ".") {
					decimal += ".0"
				}
				return json.Number(decimal)
			}
		}
	}
	return value
}

// encoding/json always escapes two valid UTF-8 separators. Python writes them literally.
func pythonUnicodeEscapes(data []byte) []byte {
	var out bytes.Buffer
	for index := 0; index < len(data); index++ {
		if data[index] == '\\' && index+1 < len(data) {
			switch {
			case data[index+1] == '\\':
				out.Write(data[index : index+2])
				index++
				continue
			case bytes.HasPrefix(data[index:], []byte(`\u2028`)):
				out.WriteRune('\u2028')
				index += 5
				continue
			case bytes.HasPrefix(data[index:], []byte(`\u2029`)):
				out.WriteRune('\u2029')
				index += 5
				continue
			}
		}
		out.WriteByte(data[index])
	}
	return out.Bytes()
}
func sha(data []byte) string { hash := sha256.Sum256(data); return hex.EncodeToString(hash[:]) }

func openRegular(path string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		if err == nil {
			err = errors.New("通常のファイルを指定してください。")
		}
		return nil, err
	}
	return file, nil
}
func readText(path string) ([]byte, error) {
	file, err := openRegular(path, unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxInput+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxInput || !utf8.Valid(content) {
		return nil, errors.New("入力ファイルの上限またはUTF-8形式を確認してください。")
	}
	return content, nil
}
func readJSON(path string, dst any) error {
	data, err := readText(path)
	if err != nil {
		return err
	}
	return decode(data, dst)
}
func lock(path string, nonblocking bool) (*os.File, error) {
	fd, err := openRegular(path, unix.O_CREAT|unix.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	op := unix.LOCK_EX
	if nonblocking {
		op |= unix.LOCK_NB
	}
	if err = unix.Flock(int(fd.Fd()), op); err != nil {
		fd.Close()
		return nil, err
	}
	return fd, nil
}
func dir(path string, create bool, mode os.FileMode) (string, error) {
	if create {
		if err := os.MkdirAll(path, mode); err != nil {
			return "", err
		}
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && !create {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("保存先にはシンボリックリンク以外のディレクトリを指定してください。")
	}
	return path, nil
}
func directFile(directory, name string, pattern *regexp.Regexp) (string, error) {
	if !pattern.MatchString(name) {
		return "", errors.New("指定されたファイル名が無効です。")
	}
	path := filepath.Join(directory, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("指定されたファイルが見つかりません。")
	}
	return path, nil
}
func atomicWrite(path string, data []byte, replace bool) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".news-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if replace {
		if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() {
			return errors.New("保存先は通常のファイルである必要があります。")
		}
		return os.Rename(temp.Name(), path)
	}
	return os.Link(temp.Name(), path)
}
func existingFiles(directory, prefix string, pattern *regexp.Regexp) ([]string, error) {
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || !pattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			paths = append(paths, filepath.Join(directory, entry.Name()))
		}
	}
	return paths, nil
}
func stem(path string) string { return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) }

type moment struct {
	time.Time
	dateOnly bool
}

func parseMoment(s string) (moment, error) {
	if dayPattern.MatchString(s) {
		t, e := time.Parse("2006-01-02", s)
		return moment{t, true}, e
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05Z07", "2006-01-02T15:04Z07:00", "2006-01-02T15:04Z0700", "2006-01-02T15:04Z07"} {
		if t, err := time.Parse(layout, s); err == nil {
			return moment{t.Truncate(time.Microsecond), false}, nil
		}
	}
	return moment{}, errors.New("時刻付き日時には T とタイムゾーンが必要です。")
}
func dateTime(t time.Time) string {
	if t.Nanosecond() != 0 {
		return t.Format("2006-01-02T15:04:05.000000-07:00")
	}
	return t.Format("2006-01-02T15:04:05-07:00")
}
func (m moment) iso() string {
	if m.dateOnly {
		return m.Format("2006-01-02")
	}
	return dateTime(m.Time)
}
func (m moment) bounds(zone *time.Location) (time.Time, time.Time) {
	if !m.dateOnly {
		return m.Time, m.Time
	}
	startZone, endZone := zone, zone
	if zone == nil {
		startZone = time.FixedZone("", 14*3600)
		endZone = time.FixedZone("", -12*3600)
	}
	y, month, d := m.Date()
	return time.Date(y, month, d, 0, 0, 0, 0, startZone), time.Date(y, month, d+1, 0, 0, 0, 0, endZone)
}
func (m moment) window(start, end time.Time, zone *time.Location) string {
	first, last := m.bounds(zone)
	if last.Before(start) || (m.dateOnly && last.Equal(start)) || first.After(end) {
		return "outside"
	}
	if first.Before(start) || last.After(end) {
		return "boundary"
	}
	return "inside"
}
