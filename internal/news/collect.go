package news

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type source struct {
	ID                     string        `json:"id"`
	Name                   string        `json:"name"`
	Category               string        `json:"category"`
	Method                 string        `json:"method"`
	Enabled                *bool         `json:"enabled"`
	Limit                  int           `json:"limit"`
	Hosts                  []string      `json:"allowed_hosts"`
	URL                    string        `json:"url"`
	Web                    string        `json:"web_url"`
	Mirror                 *string       `json:"mirror"`
	Additional             *string       `json:"additional_url"`
	Publisher              *bool         `json:"publisher_timestamps"`
	ArchiveHosts           []string      `json:"archive_hosts"`
	ArchivePath            *string       `json:"archive_path"`
	ArchiveDate            *string       `json:"archive_date_pattern"`
	Query                  *archiveQuery `json:"archive_query"`
	LinkPattern            *string       `json:"link_pattern"`
	LinkContext            *string       `json:"link_context"`
	pattern, archive, date *regexp.Regexp
	linkExcluded           []string
}
type archiveQuery struct {
	URL     string `json:"url"`
	Key     string `json:"key"`
	Value   string `json:"value_pattern"`
	pattern *regexp.Regexp
}

func fullRegexp(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile("^(?:" + pattern + ")$")
}

func loadSources(root string, cfg settings) ([]source, error) {
	var entries []source
	if err := readJSON(filepath.Join(root, "config/sources.json"), &entries); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("sources.json は情報源の配列を指定してください。")
	}
	ids := map[string]bool{}
	for i := range entries {
		s := &entries[i]
		if !sourcePattern.MatchString(s.ID) || ids[s.ID] || clean(s.Name, 100) == "" || s.Enabled == nil ||
			categories[s.Category] == "" || !slices.Contains([]string{"feed", "html", "hn", "kev", "nvd", "ghsa"}, s.Method) || !between(s.Limit, 1, 100) {
			return nil, fmt.Errorf("%s の設定項目を確認してください。", s.ID)
		}
		ids[s.ID] = true
		if err := s.validate(cfg.Excluded); err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
	}
	return entries, nil
}
func (s *source) validate(excluded []string) error {
	if len(s.Hosts) == 0 {
		return errors.New("allowed_hosts の形式が無効です。")
	}
	for _, host := range append(slices.Clone(s.Hosts), s.ArchiveHosts...) {
		if !validHost(host) {
			return errors.New("許可ホストの形式が無効です。")
		}
	}
	if _, err := safeURL(s.Web, excluded, nil); err != nil {
		return err
	}
	for _, raw := range []*string{&s.URL, s.Mirror, s.Additional} {
		if raw != nil {
			if _, err := safeURL(*raw, excluded, s.Hosts); err != nil {
				return err
			}
		}
	}
	if s.Publisher != nil && s.Method != "feed" {
		return errors.New("publisher_timestamps はフィードの真偽値で指定してください。")
	}
	if s.LinkContext != nil && *s.LinkContext != "trending_row" {
		return errors.New("link_context が未対応です。")
	}
	if s.Method == "html" && s.LinkPattern == nil {
		return errors.New("link_pattern が必要です。")
	}
	var err error
	if s.LinkPattern != nil {
		pattern := *s.LinkPattern
		// Keep the existing Cloudflare pattern's anchored list of excluded path prefixes.
		if tail, ok := strings.CutPrefix(pattern, "^/(?!"); ok {
			prefixes, rest, closed := strings.Cut(tail, ")")
			if closed && regexp.MustCompile(`^[a-z0-9/-]+(?:\|[a-z0-9/-]+)*$`).MatchString(prefixes) {
				s.linkExcluded = strings.Split(prefixes, "|")
				pattern = "^/" + rest
			}
		}
		s.pattern, err = regexp.Compile(pattern)
		if err != nil {
			return err
		}
	}
	if s.ArchivePath != nil || s.ArchiveHosts != nil {
		if len(s.ArchiveHosts) == 0 || s.ArchivePath == nil {
			return errors.New("archive_hosts の形式が無効です。")
		}
		s.archive, err = fullRegexp(*s.ArchivePath)
		if err != nil {
			return err
		}
	}
	if s.ArchiveDate != nil {
		s.date, err = regexp.Compile(*s.ArchiveDate)
		if err != nil {
			return err
		}
	}
	if s.Query != nil {
		if len(s.ArchiveHosts) == 0 {
			return errors.New("archive_hosts が必要です。")
		}
		if _, err = safeURL(s.Query.URL, excluded, s.ArchiveHosts); err != nil {
			return err
		}
		if !regexp.MustCompile(`^[A-Za-z0-9_]{1,40}$`).MatchString(s.Query.Key) {
			return errors.New("archive_query.key の形式が無効です。")
		}
		s.Query.pattern, err = fullRegexp(s.Query.Value)
	}
	return err
}

type getContent func(*url.URL, string) ([]byte, *url.URL, error)

var accepts = map[string]string{"json": "application/json", "xml": "application/rss+xml, application/atom+xml, application/xml, text/xml", "html": "text/html, application/xhtml+xml"}
var redirectCodes = []int{301, 302, 303, 307, 308}

func fetcher(cfg settings, s source) getContent {
	timeout := time.Duration(cfg.Requests.Timeout) * time.Second
	return func(target *url.URL, kind string) ([]byte, *url.URL, error) {
		for range 4 {
			validated, err := safeURL(target.String(), cfg.Excluded, s.Hosts)
			if err != nil {
				return nil, nil, err
			}
			host := validated.Hostname()
			dnsCtx, cancel := context.WithTimeout(context.Background(), timeout)
			addresses, err := net.DefaultResolver.LookupNetIP(dnsCtx, "ip", host)
			cancel()
			if err != nil {
				return nil, nil, fmt.Errorf("%s の名前解決に失敗しました。", host)
			}
			if len(addresses) == 0 || slices.ContainsFunc(addresses, func(ip netip.Addr) bool { return !publicIP(ip) }) {
				return nil, nil, errors.New("公開IPアドレスに限定しています。")
			}
			sort.SliceStable(addresses, func(i, j int) bool { return addresses[i].Unmap().Is4() && !addresses[j].Unmap().Is4() })
			var redirected *url.URL
			for _, ip := range addresses[:min(2, len(addresses))] {
				var data []byte
				data, redirected, err = fetchIP(validated, kind, ip.Unmap(), timeout, cfg.Requests.Bytes)
				if err == nil {
					if redirected == nil {
						return data, validated, nil
					}
					break
				}
				var rejected fetchRejection
				if errors.As(err, &rejected) {
					return nil, nil, rejected
				}
			}
			if redirected == nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return nil, nil, errors.New("応答本文の取得がタイムアウトしました。")
				}
				return nil, nil, fmt.Errorf("%s のHTTPS取得に失敗しました。", host)
			}
			target = redirected
		}
		return nil, nil, errors.New("リダイレクト回数の上限を超えました。")
	}
}

type fetchRejection string

func (r fetchRejection) Error() string { return string(r) }

func fetchIP(target *url.URL, kind string, ip netip.Addr, timeout time.Duration, maxBytes int64) ([]byte, *url.URL, error) {
	dialer := net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, ResponseHeaderTimeout: timeout, TLSHandshakeTimeout: timeout,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), "443"))
		},
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequest("GET", target.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("User-Agent", "tech-news-kit/0.1")
	request.Header.Set("Accept", accepts[kind])
	request.Header.Set("Accept-Encoding", "identity")
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if slices.Contains(redirectCodes, response.StatusCode) {
		next, err := response.Location()
		if err != nil {
			return nil, nil, fetchRejection("リダイレクト先がありません。")
		}
		return nil, next, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, fetchRejection(fmt.Sprintf("HTTP %d", response.StatusCode))
	}
	if !strings.EqualFold(first(response.Header.Get("Content-Encoding"), "identity"), "identity") {
		return nil, nil, fetchRejection("未対応のHTTPコンテンツ圧縮です。")
	}
	if response.ContentLength > maxBytes {
		return nil, nil, fetchRejection("取得サイズの上限を超えました。")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return nil, nil, fetchRejection("取得サイズの上限を超えました。")
	}
	return data, nil, err
}

func targetURL(raw string) (*url.URL, error) { return url.Parse(raw) }

func candidate(target, title string, m moment, reference, kind string) object {
	row := object{"url": target, "title": clean(title, 140), "source_datetime": nil, "date_kind": nil, "reference": nil}
	if !m.IsZero() {
		row["source_datetime"], row["date_kind"] = m.iso(), kind
	}
	if reference != "" {
		row["reference"] = clean(reference, 250)
	}
	return row
}

func htmlRows(get getContent, raw string, s source, cfg settings) ([]any, error) {
	target, err := targetURL(raw)
	if err != nil {
		return nil, err
	}
	data, base, err := get(target, "html")
	if err != nil {
		return nil, err
	}
	tokens := html.NewTokenizer(bytes.NewReader(data))
	rows := []any{}
	seen := map[string]bool{}
	var href string
	var contents []string
	var hidden int
	var inRow, inHeading bool
	trending := s.LinkContext != nil && *s.LinkContext == "trending_row"
	for len(rows) < s.Limit {
		switch tokens.Next() {
		case html.ErrorToken:
			if tokens.Err() == io.EOF {
				return rows, nil
			}
			return nil, tokens.Err()
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			attrs := map[string]string{}
			for _, a := range token.Attr {
				attrs[a.Key] = a.Val
			}
			switch token.Data {
			case "script", "style", "template":
				hidden++
			case "article":
				inRow = slices.Contains(strings.Fields(attrs["class"]), "Box-row")
			case "h2", "h3":
				inHeading = inRow
			case "a":
				_, markedHidden := attrs["hidden"]
				if hidden == 0 && (!trending || inHeading) && !markedHidden && attrs["aria-hidden"] != "true" && attrs["href"] != "" {
					href, contents = attrs["href"], nil
				}
			}
		case html.EndTagToken:
			switch tokens.Token().Data {
			case "script", "style", "template":
				hidden = max(0, hidden-1)
			case "article":
				inRow = false
			case "h2", "h3":
				inHeading = false
			case "a":
				if href == "" {
					continue
				}
				resolved, err := base.Parse(href)
				href = ""
				if err != nil {
					continue
				}
				link, err := safeURL(resolved.String(), cfg.Excluded, s.Hosts)
				if err != nil || seen[link.String()] || s.pattern == nil || !s.matchesLink(link.EscapedPath()) {
					continue
				}
				title := clean(strings.Join(contents, " "), 140)
				if title != "" {
					seen[link.String()] = true
					rows = append(rows, candidate(link.String(), title, moment{}, "", "listed"))
				}
			}
		case html.TextToken:
			if href != "" && hidden == 0 {
				contents = append(contents, tokens.Token().Data)
			}
		}
	}
	return rows, nil
}

type xmlField struct {
	XMLName xml.Name
	Href    *string `xml:"href,attr"`
	Rel     *string `xml:"rel,attr"`
	Text    string  `xml:",chardata"`
}
type xmlEntry struct {
	Fields []xmlField `xml:",any"`
}

var bannedXML = regexp.MustCompile(`(?i)<!\s*(?:DOCTYPE|ENTITY)\b`)

func feedTime(raw string) moment {
	if m, err := parseMoment(raw); err == nil {
		if !m.dateOnly {
			m.Time = m.In(jst)
		}
		return m
	}
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, "Mon, 2 Jan 2006 15:04:05 -0700"} {
		if t, err := time.Parse(layout, raw); err == nil {
			name, offset := t.Zone()
			if offset != 0 || name == "GMT" || name == "UTC" || strings.HasSuffix(raw, "+0000") || strings.HasSuffix(raw, "-0000") {
				return moment{t, false}
			}
		}
	}
	return moment{}
}

func feedRows(get getContent, s source, cfg settings, start, end time.Time) ([]any, error) {
	target, err := targetURL(s.URL)
	if err != nil {
		return nil, err
	}
	data, base, err := get(target, "xml")
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bannedXML.Match(data) {
		return nil, errors.New("DTD・エンティティ宣言を含むXMLまたは非UTF-8のXMLを拒否しました。")
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	rows := []any{}
	var root string
	var channel bool
	var entries, depth int
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch el := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if root != "" || !slices.Contains([]string{"rss", "feed", "RDF"}, el.Name.Local) {
					return nil, errors.New("RSSまたはAtomとして認識できません。")
				}
				root = el.Name.Local
			}
			depth++
			switch el.Name.Local {
			case "channel":
				if depth == 2 {
					channel = true
				}
			case "item", "entry":
				entries++
				var entry xmlEntry
				if err = d.DecodeElement(&entry, &el); err != nil {
					return nil, err
				}
				depth--
				if row := feedEntry(entry, base, s, cfg, start, end); row != nil && len(rows) < s.Limit {
					rows = append(rows, row)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	if root == "" || (root != "feed" && entries == 0 && !channel) {
		return nil, errors.New("フィードのチャンネルが見つかりません。")
	}
	return rows, nil
}
func feedEntry(entry xmlEntry, base *url.URL, s source, cfg settings, start, end time.Time) object {
	fields := map[string]string{}
	for _, f := range entry.Fields {
		key, value := f.XMLName.Local, f.Text
		if key == "link" {
			if f.Rel != nil && *f.Rel != "alternate" {
				continue
			}
			if f.Href != nil {
				value = *f.Href
			}
		}
		if value != "" && fields[key] == "" {
			fields[key] = strings.TrimSpace(value)
		}
	}
	raw := first(fields["origLink"], fields["link"])
	if raw == "" {
		return nil
	}
	resolved, err := base.Parse(raw)
	if err != nil {
		return nil
	}
	if resolved.Scheme == "http" && slices.Contains(s.Hosts, resolved.Host) {
		resolved.Scheme = "https"
	}
	link, err := safeURL(resolved.String(), cfg.Excluded, nil)
	if err != nil {
		return nil
	}
	published := feedTime(first(fields["published"], fields["pubDate"], fields["issued"]))
	updated := feedTime(first(fields["updated"], fields["modified"], fields["date"]))
	m, kind := published, "published"
	if published.IsZero() {
		m, kind = updated, "updated_or_listed"
	} else if published.window(start, end, nil) == "outside" {
		if updated.IsZero() || updated.window(start, end, nil) == "outside" {
			return nil
		}
		m, kind = updated, "updated"
	}
	return candidate(link.String(), fields["title"], m, first(fields["comments"], fields["guid"]), kind)
}

func getJSON(get getContent, target *url.URL) (any, error) {
	data, _, err := get(target, "json")
	if err != nil {
		return nil, err
	}
	var result any
	if err = decode(data, &result); err != nil {
		return nil, errors.New("応答の確認に失敗しました (JSON)。")
	}
	return result, nil
}

func apiRows(get getContent, s source, cfg settings, start, end time.Time) ([]any, bool, error) {
	target, err := targetURL(s.URL)
	if err != nil {
		return nil, false, err
	}
	switch s.Method {
	case "hn":
		return hnRows(get, target, s, cfg, start, end)
	case "kev":
		return kevRows(get, target, s, start, end)
	case "nvd":
		return nvdRows(get, target, s, start, end)
	default:
		return ghsaRows(get, target, s, cfg, start, end)
	}
}

var badAPI = errors.New("応答の確認に失敗しました。")

func hnRows(get getContent, target *url.URL, s source, cfg settings, start, end time.Time) ([]any, bool, error) {
	top, err := getJSON(get, target)
	if err != nil {
		return nil, false, err
	}
	latest, err := getJSON(get, target.ResolveReference(&url.URL{Path: "newstories.json"}))
	if err != nil {
		return nil, false, err
	}
	if arr(top) == nil || arr(latest) == nil {
		return nil, false, badAPI
	}
	perList := (s.Limit + 1) / 2
	lists := append(slices.Clone(arr(latest)[:min(perList, len(arr(latest)))]), arr(top)[:min(perList, len(arr(top)))]...)
	used := map[int64]bool{}
	rows := []any{}
	partial := false
	for _, raw := range lists {
		id, ok := integerValue(raw)
		if !ok || id <= 0 || used[id] {
			continue
		}
		if len(used) >= s.Limit {
			break
		}
		used[id] = true
		fetched, err := getJSON(get, target.ResolveReference(&url.URL{Path: fmt.Sprintf("item/%d.json", id)}))
		if err != nil {
			partial = true
			continue
		}
		item := obj(fetched)
		if str(item["type"]) != "story" || boolean(item["dead"]) || boolean(item["deleted"]) {
			continue
		}
		discussion := fmt.Sprintf("https://news.ycombinator.com/item?id=%d", id)
		link, err := safeURL(first(str(item["url"]), discussion), cfg.Excluded, nil)
		observed, ok := number(item["time"])
		if err != nil || !ok || observed < 0 || observed > 253402300799 {
			partial = true
			continue
		}
		t := time.Unix(int64(observed), int64((observed-float64(int64(observed)))*1e9)).UTC()
		if !t.After(end) && (!t.Before(start) || link.String() != discussion) {
			rows = append(rows, candidate(link.String(), str(item["title"]), moment{t, false}, discussion, "listed"))
		}
	}
	return rows, partial, nil
}
func kevRows(get getContent, target *url.URL, s source, start, end time.Time) ([]any, bool, error) {
	body, err := getJSON(get, target)
	if err != nil {
		return nil, false, err
	}
	items := arr(obj(body)["vulnerabilities"])
	if items == nil {
		return nil, false, badAPI
	}
	rows := []any{}
	for i := len(items) - 1; i >= 0; i-- {
		item := obj(items[i])
		m, err := parseMoment(str(item["dateAdded"]))
		if err != nil || !m.dateOnly {
			return nil, false, badAPI
		}
		if m.window(start, end, nil) == "outside" {
			continue
		}
		id := str(item["cveID"])
		if id == "" {
			return nil, false, badAPI
		}
		link := "https://www.cisa.gov/known-exploited-vulnerabilities-catalog?search_api_fulltext=" + url.QueryEscape(id)
		row := candidate(link, str(item["vulnerabilityName"]), m, id, "kev_added")
		row["exploited"] = true
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return str(obj(rows[i])["source_datetime"]) > str(obj(rows[j])["source_datetime"])
	})
	return rows[:min(s.Limit, len(rows))], len(rows) > s.Limit, nil
}

type nvdRank struct {
	item       object
	score      float64
	scoreValue any
	exploited  bool
}

func nvdRows(get getContent, target *url.URL, s source, start, end time.Time) ([]any, bool, error) {
	const layout = "2006-01-02T15:04:05.000-07:00"
	query := url.Values{"pubStartDate": {start.UTC().Format(layout)}, "pubEndDate": {end.UTC().Format(layout)}, "resultsPerPage": {"200"}}
	target.RawQuery = query.Encode() + "&noRejected"
	body, err := getJSON(get, target)
	if err != nil {
		return nil, false, err
	}
	items := arr(obj(body)["vulnerabilities"])
	total, ok := integerValue(obj(body)["totalResults"])
	if items == nil || !ok {
		return nil, false, badAPI
	}
	ranks := make([]nvdRank, 0, len(items))
	for _, entry := range items {
		item := obj(obj(entry)["cve"])
		rank := nvdRank{item: item, exploited: str(item["cisaExploitAdd"]) != ""}
		for _, metrics := range obj(item["metrics"]) {
			for _, metric := range arr(metrics) {
				value, found := obj(obj(metric)["cvssData"])["baseScore"]
				if !found {
					value = 0
				}
				if v, ok := number(value); ok && v >= 0 && v <= 10 && (rank.scoreValue == nil || v > rank.score) {
					rank.score, rank.scoreValue = v, value
				}
			}
		}
		ranks = append(ranks, rank)
	}
	sort.SliceStable(ranks, func(i, j int) bool {
		a, b := ranks[i], ranks[j]
		if a.exploited != b.exploited {
			return a.exploited
		}
		if a.score != b.score {
			return a.score > b.score
		}
		return str(a.item["published"]) > str(b.item["published"])
	})
	rows := []any{}
	for _, rank := range ranks[:min(len(ranks), s.Limit)] {
		m, err := parseMoment(str(rank.item["published"]))
		if err != nil {
			m, err = parseMoment(str(rank.item["published"]) + "Z")
			if err != nil {
				return nil, false, badAPI
			}
		}
		id := str(rank.item["id"])
		if id == "" || m.dateOnly {
			return nil, false, badAPI
		}
		row := candidate("https://nvd.nist.gov/vuln/detail/"+url.PathEscape(id), id, m, id, "nvd_published")
		if rank.scoreValue != nil {
			row["cvss"] = rank.scoreValue
		}
		if rank.exploited {
			row["exploited"] = true
		}
		rows = append(rows, row)
	}
	return rows, total > int64(len(rows)), nil
}
func ghsaRows(get getContent, target *url.URL, s source, cfg settings, start, end time.Time) ([]any, bool, error) {
	query := url.Values{"type": {"reviewed"}, "sort": {"updated"}, "direction": {"desc"}, "per_page": {strconv.Itoa(s.Limit)},
		"updated": {">=" + start.UTC().Format("2006-01-02T15:04:05-07:00")}}
	target.RawQuery = query.Encode()
	body, err := getJSON(get, target)
	if err != nil {
		return nil, false, err
	}
	if arr(body) == nil {
		return nil, false, badAPI
	}
	rows := []any{}
	for _, raw := range arr(body) {
		item := obj(raw)
		m, err := parseMoment(str(item["updated_at"]))
		if err != nil || m.dateOnly {
			return nil, false, badAPI
		}
		if m.After(end) || str(item["withdrawn_at"]) != "" {
			continue
		}
		m.Time = m.In(jst)
		link, err := safeURL(str(item["html_url"]), cfg.Excluded, nil)
		if err != nil {
			return nil, false, err
		}
		row := candidate(link.String(), str(item["summary"]), m, str(item["ghsa_id"]), "updated")
		if value := str(item["severity"]); value != "" {
			row["severity"] = value
		}
		rows = append(rows, row)
	}
	return rows, len(arr(body)) >= s.Limit, nil
}

func collectSource(s source, cfg settings, start, end time.Time, get getContent) object {
	result := object{"id": s.ID, "name": s.Name, "category": s.Category, "web_url": s.Web, "status": "ok", "detail": "", "candidates": []any{}}
	switch s.Method {
	case "html":
		targets := []string{s.URL}
		if s.Additional != nil {
			targets = append(targets, *s.Additional)
		}
		batches := make([][]any, len(targets))
		var firstErr error
		for i, target := range targets {
			rows, err := htmlRows(get, target, s, cfg)
			batches[i] = rows
			if err == nil && len(rows) == 0 {
				err = errors.New("一覧の候補リンクが見つかりません。")
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		rows := []any{}
		for i := 0; i < s.Limit; i++ {
			for _, batch := range batches {
				if i < len(batch) && len(rows) < s.Limit {
					rows = append(rows, batch[i])
				}
			}
		}
		if firstErr != nil {
			if len(rows) == 0 {
				result["status"], result["detail"] = "failed", firstErr.Error()
			} else {
				result["status"], result["detail"] = "partial", "一部の一覧を取得できませんでした。"
			}
		}
		result["candidates"] = rows
	case "feed":
		rows, err := feedRows(get, s, cfg, start, end)
		if err == nil {
			result["candidates"] = rows
			break
		}
		result["status"], result["detail"] = "failed", err.Error()
		if s.pattern != nil {
			if fallback, err := htmlRows(get, s.Web, s, cfg); err == nil && len(fallback) > 0 {
				result["status"], result["detail"], result["candidates"] = "fallback", "公式一覧を使用しました。", fallback
			}
		}
	default:
		rows, partial, err := apiRows(get, s, cfg, start, end)
		if err == nil {
			result["candidates"] = rows
			if partial {
				result["status"], result["detail"] = "partial", "一部の候補が取得上限または個別取得失敗の対象です。"
			}
			break
		}
		result["status"], result["detail"] = "failed", err.Error()
		if s.Mirror != nil {
			s.URL = *s.Mirror
			if rows, partial, err = apiRows(get, s, cfg, start, end); err == nil {
				result["status"], result["detail"], result["candidates"] = "fallback", "公式ミラーを使用しました。", rows
				if partial {
					result["status"] = "partial"
				}
			}
		}
	}
	return result
}

func collectAll(sources []source, cfg settings, now time.Time, hours int) object {
	enabled := enabledSources(sources)
	start := now.Add(-time.Duration(hours) * time.Hour)
	rows := make([]any, len(enabled))
	var workers sync.WaitGroup
	budget := make(chan struct{}, cfg.Requests.Workers)
	for i, s := range enabled {
		budget <- struct{}{}
		workers.Go(func() {
			defer func() { <-budget }()
			rows[i] = collectSource(s, cfg, start, now, fetcher(cfg, s))
		})
	}
	workers.Wait()
	return object{"window_start": dateTime(start), "window_end": dateTime(now), "sources": rows}
}
func enabledSources(sources []source) []source {
	var enabled []source
	for _, s := range sources {
		if s.Enabled != nil && *s.Enabled {
			enabled = append(enabled, s)
		}
	}
	return enabled
}

func (s source) matchesLink(path string) bool {
	for _, prefix := range s.linkExcluded {
		if strings.HasPrefix(path, "/"+prefix) {
			return false
		}
	}
	return s.pattern.MatchString(path)
}
