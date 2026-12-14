package news

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

var events = map[string]string{"new": "新規公開", "kev": "KEV追加", "fix": "修正版公開", "update": "重要な続報"}
var identifierPattern = regexp.MustCompile(`(?i)^(?:CVE-\d{4}-\d{4,}|GHSA-[2-9cfghjmpqrvwx]{4}(?:-[2-9cfghjmpqrvwx]{4}){2}|JVN(?:VU)?#[a-f0-9]{8}|JVNDB-\d{4}-\d+)$`)
var keyPattern = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._:/+-]{0,119}$`)
var historyLine = regexp.MustCompile(`^<!-- tech-news-history v1: ([a-f0-9,]*) -->$`)
var statusNames = map[string]string{"ok": "取得済み", "partial": "一部取得", "fallback": "代替経路で取得", "failed": "未取得"}
var tracking = map[string]bool{"gclid": true, "fbclid": true, "ref_src": true, "mc_cid": true, "mc_eid": true}

type citation struct{ name, address string }
type followup struct {
	label, date string
	source      citation
}
type securityDetails struct{ severity, detail, exploitation, affected, mitigation string }
type story struct {
	title, summary, impact, category, kind, published, eventKey, reach, effect, topic string
	importance, reason                                                                string
	event                                                                             *followup
	security                                                                          *securityDetails
	primary                                                                           citation
	links                                                                             []citation
	identifiers                                                                       []string
	boundary, action                                                                  bool
}
type reportStatus struct {
	name, status string
	count        int
	checked      bool
}

func latestPath(root, directory, target string, pattern *regexp.Regexp, prefix string) (string, error) {
	path, err := dir(filepath.Join(root, directory), false, 0)
	if err != nil {
		return "", err
	}
	if target != "" {
		return directFile(path, strings.TrimPrefix(target, directory+"/"), pattern)
	}
	files, err := existingFiles(path, prefix, pattern)
	if err != nil || len(files) == 0 {
		return "", err
	}
	return files[len(files)-1], nil
}
func cleanField(row object, key string, limit int) (string, error) {
	value := clean(str(row[key]), limit)
	if value == "" {
		return "", fmt.Errorf("%s が空です。", key)
	}
	return value, nil
}
func choice(row object, key string, options ...string) (string, error) {
	value := str(row[key])
	if !slices.Contains(options, value) {
		return "", fmt.Errorf("%s の値が無効です。", key)
	}
	return value, nil
}
func sourceLink(raw any, cfg settings) (citation, error) {
	row := obj(raw)
	if row == nil {
		return citation{}, errors.New("出典は名前とURLを持つオブジェクトで指定してください。")
	}
	name, err := cleanField(row, "name", 100)
	if err != nil {
		return citation{}, err
	}
	address, err := safeURL(str(row["url"]), cfg.Excluded, nil)
	if err != nil {
		return citation{}, err
	}
	return citation{name, address.String()}, nil
}
func itemTime(raw object, key string) (moment, *time.Location, error) {
	m, err := parseMoment(str(raw[key]))
	if err != nil {
		return m, nil, err
	}
	if !m.dateOnly {
		m.Time = m.In(jst)
		return m, nil, nil
	}
	if raw[key+"_zone"] == nil {
		return m, nil, nil
	}
	zoneName := str(raw[key+"_zone"])
	if zoneName == "" || zoneName == "Local" {
		return m, nil, fmt.Errorf("%s_zone はIANAタイムゾーンを指定してください。", key)
	}
	zone, err := time.LoadLocation(zoneName)
	if err != nil {
		return m, nil, fmt.Errorf("%s_zone を確認してください。", key)
	}
	return m, zone, nil
}
func displayTime(t time.Time) string { return t.In(jst).Format("2006-01-02 15:04:05 JST") }
func displayMoment(m moment, zone *time.Location) string {
	if !m.dateOnly {
		return displayTime(m.Time)
	}
	suffix := "原典日付・時刻未確認"
	if zone != nil {
		suffix = zone.String() + "・時刻未確認"
	}
	return m.iso() + "（" + suffix + "）"
}
func rankStory(s story) (string, string) {
	broad, material := s.reach == "broad", s.effect == "material"
	if sec := s.security; sec != nil {
		critical := sec.severity == "critical"
		switch {
		case sec.exploitation == "confirmed":
			return "high", "実際の悪用が確認されています。"
		case critical && (broad || s.action):
			return "high", "深刻度が重大で、影響範囲または対策の必要性が確認されています。"
		case critical || sec.severity == "high" || (material && (broad || s.action)):
			return "medium", "深刻度または実務への影響を踏まえ、確認が必要です。"
		}
	} else if material {
		if s.action && broad {
			return "high", "影響範囲が広く、利用者の対応が必要です。"
		}
		if s.action || broad {
			return "medium", "利用者への具体的な影響があります。"
		}
	}
	return "low", "確認できた影響が限定的です。"
}
func readStory(raw object, cfg settings, start, end time.Time) (*story, error) {
	if raw == nil {
		return nil, errors.New("記事はオブジェクトで指定してください。")
	}
	primary, err := sourceLink(raw["primary"], cfg)
	if err != nil {
		return nil, err
	}
	published, pubZone, err := itemTime(raw, "published")
	if err != nil {
		return nil, err
	}
	category, kind := str(raw["category"]), str(raw["kind"])
	if categories[category] == "" || events[kind] == "" {
		return nil, errors.New("category または kind の値が無効です。")
	}
	s := &story{category: category, kind: kind, primary: primary, links: []citation{primary}, published: displayMoment(published, pubZone)}
	relevant, relZone := published, pubZone
	if kind != "new" {
		relevant, relZone, err = itemTime(raw, "event_date")
		if err != nil {
			return nil, err
		}
		eventKey := str(raw["event_key"])
		if !keyPattern.MatchString(eventKey) {
			return nil, errors.New("続報には event_key が必要です。")
		}
		pubFirst, _ := published.bounds(pubZone)
		_, relLast := relevant.bounds(relZone)
		if relLast.Before(pubFirst) || (relLast.Equal(pubFirst) && relevant.dateOnly) {
			return nil, errors.New("続報の日付が初出日時より前です。")
		}
		link, err := sourceLink(raw["event_source"], cfg)
		if err != nil {
			return nil, err
		}
		s.eventKey = strings.ToLower(eventKey)
		s.event = &followup{events[kind], displayMoment(relevant, relZone), link}
		if link.address == primary.address {
			s.links[0] = link
		} else {
			s.links = append(s.links, link)
		}
	}
	eligibility := relevant.window(start, end, relZone)
	if eligibility == "outside" {
		return nil, nil
	}
	s.boundary = eligibility == "boundary"
	if ids, found := raw["identifiers"]; found {
		if arr(ids) == nil || len(arr(ids)) > 50 {
			return nil, errors.New("identifiers に有効なCVE・GHSA・JVN IDを指定してください。")
		}
		for _, val := range arr(ids) {
			id := str(val)
			if !identifierPattern.MatchString(id) {
				return nil, errors.New("identifiers に有効なCVE・GHSA・JVN IDを指定してください。")
			}
			id = strings.ToUpper(id)
			if !slices.Contains(s.identifiers, id) {
				s.identifiers = append(s.identifiers, id)
			}
		}
	}
	if raw["topic_key"] != nil {
		if !keyPattern.MatchString(str(raw["topic_key"])) {
			return nil, errors.New("topic_key に英数字で構成した製品・発表の識別子を指定してください。")
		}
		s.topic = strings.ToLower(str(raw["topic_key"]))
	}
	if supporting, found := raw["supporting"]; found {
		if arr(supporting) == nil || len(arr(supporting)) > 4 {
			return nil, errors.New("supporting は最大4件の配列です。")
		}
		for _, entry := range arr(supporting) {
			link, err := sourceLink(entry, cfg)
			if err != nil {
				return nil, err
			}
			s.links = addCitation(s.links, link)
		}
	}
	if s.title, err = cleanField(raw, "title", 150); err != nil {
		return nil, err
	}
	if s.summary, err = cleanField(raw, "summary", 450); err != nil {
		return nil, err
	}
	if s.impact, err = cleanField(raw, "impact", 450); err != nil {
		return nil, err
	}
	if s.reach, err = choice(raw, "reach", "broad", "limited", "unknown"); err != nil {
		return nil, err
	}
	if s.effect, err = choice(raw, "effect", "material", "minor", "unknown"); err != nil {
		return nil, err
	}
	action, ok := raw["action_required"].(bool)
	if !ok {
		return nil, errors.New("action_required は true または false を指定してください。")
	}
	s.action = action
	if category == "security" {
		s.security, err = readSecurity(obj(raw["security"]))
		if err != nil {
			return nil, err
		}
	}
	if kind == "kev" && (s.security == nil || s.security.exploitation != "confirmed" || !slices.ContainsFunc(s.identifiers, func(id string) bool { return strings.HasPrefix(id, "CVE-") })) {
		return nil, errors.New("KEV追加の記事は悪用確認を記録してください。")
	}
	s.importance, s.reason = rankStory(*s)
	return s, nil
}
func readSecurity(raw object) (*securityDetails, error) {
	if raw == nil {
		return nil, errors.New("セキュリティ記事には security の情報が必要です。")
	}
	sec := new(securityDetails)
	var err error
	if sec.severity, err = choice(raw, "severity", "critical", "high", "medium", "low", "unknown"); err != nil {
		return nil, err
	}
	if sec.exploitation, err = choice(raw, "exploitation", "confirmed", "not_reported", "unknown"); err != nil {
		return nil, err
	}
	if sec.detail, err = cleanField(raw, "severity_detail", 220); err != nil {
		return nil, err
	}
	if sec.affected, err = cleanField(raw, "affected", 450); err != nil {
		return nil, err
	}
	if sec.mitigation, err = cleanField(raw, "mitigation", 450); err != nil {
		return nil, err
	}
	return sec, nil
}
func addCitation(links []citation, link citation) []citation {
	if slices.ContainsFunc(links, func(other citation) bool { return other.address == link.address }) {
		return links
	}
	return append(links, link)
}
func canonical(target string) string {
	link, err := url.Parse(target)
	if err != nil {
		return target
	}
	params := link.Query()
	for key, values := range params {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "utm_") || tracking[lower] {
			delete(params, key)
		} else {
			slices.Sort(values)
		}
	}
	path := strings.TrimRight(link.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	address := "https://" + link.Host + path
	if query := params.Encode(); query != "" {
		address += "?" + query
	}
	return address
}
func aliases(s story) []string {
	values := []string{"url:" + canonical(s.primary.address)}
	for _, id := range s.identifiers {
		values = append(values, "id:"+id)
	}
	if s.topic != "" {
		values = append(values, "topic:"+s.topic)
	}
	return values
}
func fingerprints(s story) []string {
	suffix := "|" + s.kind + ":" + s.eventKey
	var values []string
	for _, key := range aliases(s) {
		values = append(values, sha([]byte(key+suffix)))
	}
	return values
}
func history(directory string) (map[string]bool, error) {
	result := map[string]bool{}
	paths, err := existingFiles(directory, "", reportPattern)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		data, err := readText(path)
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimRightFunc(string(data), func(r rune) bool { return strings.ContainsRune(" \t\r\n", r) }), "\n")
		if match := historyLine.FindStringSubmatch(lines[len(lines)-1]); len(match) > 0 && match[1] != "" {
			for _, key := range strings.Split(match[1], ",") {
				result[key] = true
			}
		}
	}
	return result, nil
}

type storyGroup struct {
	keys    map[string]bool
	stories []story
	event   string
}

func selectStories(stories []story, cfg settings, previous map[string]bool) ([]story, []string) {
	var eligible []story
	for _, s := range stories {
		if levels[s.importance] >= levels[cfg.Importance] && !slices.ContainsFunc(fingerprints(s), func(key string) bool { return previous[key] }) {
			eligible = append(eligible, s)
		}
	}
	order := map[string]int{"kev": 0, "fix": 1, "update": 2, "new": 3}
	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if a.importance != b.importance {
			return levels[a.importance] > levels[b.importance]
		}
		if a.kind != b.kind {
			return order[a.kind] < order[b.kind]
		}
		if a.boundary != b.boundary {
			return !a.boundary
		}
		return a.category == "security" && b.category != "security"
	})
	var groups []*storyGroup
	for _, s := range eligible {
		keys := aliases(s)
		event := ""
		if s.eventKey != "" {
			event = s.kind + ":" + s.eventKey
		}
		var firstGroup *storyGroup
		kept := groups[:0]
		for _, group := range groups {
			matches := slices.ContainsFunc(keys, func(key string) bool { return group.keys[key] })
			if !matches || (event != "" && group.event != "" && event != group.event) {
				kept = append(kept, group)
				continue
			}
			event = first(event, group.event)
			if firstGroup == nil {
				firstGroup = group
				kept = append(kept, group)
				group.stories = append(group.stories, s)
				continue
			}
			for key := range group.keys {
				firstGroup.keys[key] = true
			}
			firstGroup.stories = append(firstGroup.stories, group.stories...)
		}
		groups = kept
		if firstGroup == nil {
			firstGroup = &storyGroup{keys: map[string]bool{}, stories: []story{s}}
			groups = append(groups, firstGroup)
		}
		firstGroup.event = event
		for _, key := range keys {
			firstGroup.keys[key] = true
		}
	}
	var selected []story
	hashSet := map[string]bool{}
	for _, group := range groups[:min(len(groups), cfg.Stories)] {
		s := group.stories[0]
		s.links = slices.Clone(s.links)
		s.identifiers = slices.Clone(s.identifiers)
		var affected, mitigation []string
		for _, item := range group.stories {
			for _, key := range fingerprints(item) {
				hashSet[key] = true
			}
			for _, link := range item.links {
				s.links = addCitation(s.links, link)
			}
			for _, id := range item.identifiers {
				if !slices.Contains(s.identifiers, id) {
					s.identifiers = append(s.identifiers, id)
				}
			}
			if sec := item.security; sec != nil {
				if !slices.Contains(affected, sec.affected) {
					affected = append(affected, sec.affected)
				}
				if !slices.Contains(mitigation, sec.mitigation) {
					mitigation = append(mitigation, sec.mitigation)
				}
			}
		}
		if s.security != nil {
			sec := *s.security
			sec.affected = strings.Join(affected, "／")
			sec.mitigation = strings.Join(mitigation, "／")
			s.security = &sec
		}
		s.links = s.links[:min(len(s.links), 8)]
		s.identifiers = s.identifiers[:min(len(s.identifiers), 50)]
		selected = append(selected, s)
	}
	var hashes []string
	for hash := range hashSet {
		hashes = append(hashes, hash)
	}
	slices.Sort(hashes)
	return selected, hashes
}
func markdown(s string) string {
	s = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
	var escaped strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_{}[]#|", r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return escaped.String()
}
func (link citation) markdown() string {
	return "[" + markdown(link.name) + "](<" + link.address + ">)"
}
func label(importance string) string {
	if importance == "high" {
		return "高"
	}
	return "中"
}
func render(stories []story, hashes []string, statuses []reportStatus, start, end, now time.Time, batchID string) []byte {
	lines := []string{"# ITニュースレポート", "",
		"- 対象期間　" + displayTime(start) + " ～ " + displayTime(end), "- 作成日時　" + displayTime(now),
		fmt.Sprintf("- 掲載件数　%d", len(stories)), "", "## 主なニュース", ""}
	if len(stories) > 0 {
		for _, s := range stories[:min(3, len(stories))] {
			lines = append(lines, "- "+markdown(s.title)+"（"+label(s.importance)+"）")
		}
	} else if !slices.ContainsFunc(statuses, func(s reportStatus) bool { return s.status != "failed" || s.checked }) {
		lines = append(lines, "情報源を確認できなかったため、掲載の有無を判断できませんでした。")
	} else {
		lines = append(lines, "確認できた範囲で、掲載基準を満たす未掲載の項目はありませんでした。")
	}
	exploit := map[string]string{"confirmed": "確認あり", "not_reported": "確認の報告なし", "unknown": "確認できず"}
	for _, category := range categoryOrder {
		if !slices.ContainsFunc(stories, func(s story) bool { return s.category == category }) {
			continue
		}
		lines = append(lines, "", "## "+categories[category])
		for _, s := range stories {
			if s.category != category {
				continue
			}
			lines = append(lines, "", "### "+markdown(s.title), "", "- 重要度　"+label(s.importance)+"。"+s.reason,
				"- 公開日時　"+s.published, "- 要約　"+markdown(s.summary), "- 影響　"+markdown(s.impact))
			if e := s.event; e != nil {
				lines = append(lines, "- "+e.label+"　"+e.date+" · "+e.source.markdown())
			}
			if s.boundary {
				lines = append(lines, "- 期間判定　原典の日付が対象期間の境界に該当し、公開時刻は未確認です。")
			}
			if len(s.identifiers) > 0 {
				lines = append(lines, "- 識別子　"+strings.Join(s.identifiers, "、"))
			}
			if sec := s.security; sec != nil {
				lines = append(lines, "- 深刻度　"+markdown(sec.detail), "- 悪用状況　"+exploit[sec.exploitation],
					"- 影響製品・バージョン　"+markdown(sec.affected), "- 対策　"+markdown(sec.mitigation))
			}
			var links []string
			for _, link := range s.links {
				links = append(links, link.markdown())
			}
			lines = append(lines, "- 出典　"+strings.Join(links, " · "))
		}
	}
	lines = append(lines, "", "## 取得状況", "")
	if len(statuses) == 0 {
		lines = append(lines, "収集結果ファイルに有効な情報源がありません。")
	}
	for _, s := range statuses {
		web := ""
		if s.checked {
			web = "。Webで補足確認あり"
		}
		lines = append(lines, fmt.Sprintf("- %s　%s（候補 %d 件%s）", markdown(s.name), statusNames[s.status], s.count, web))
	}
	lines = append(lines, "")
	if batchID != "" {
		lines = append(lines, "<!-- tech-news-batch v1: "+batchID+" -->")
	}
	lines = append(lines, "<!-- tech-news-history v1: "+strings.Join(hashes, ",")+" -->", "")
	return []byte(strings.Join(lines, "\n"))
}
func createReport(root string, collection, verified object, cfg settings, now time.Time, batchID string) (string, int, error) {
	if batchID != "" && !digestPattern.MatchString(batchID) {
		return "", 0, errors.New("収集データの識別子が無効です。")
	}
	start, end, err := period(collection)
	if err != nil || end.After(now) {
		return "", 0, errors.New("収集結果の対象期間が無効です。")
	}
	storiesInput, entries := arr(verified["stories"]), arr(collection["sources"])
	checked := map[string]bool{}
	var webInput []any
	if raw, found := verified["web_checked"]; found {
		webInput = arr(raw)
		if webInput == nil {
			return "", 0, errors.New("web_checked の形式を確認してください。")
		}
	}
	for _, key := range webInput {
		if !sourcePattern.MatchString(str(key)) {
			return "", 0, errors.New("web_checked の形式を確認してください。")
		}
		checked[str(key)] = true
	}
	if storiesInput == nil || entries == nil || len(storiesInput) > 400 {
		return "", 0, errors.New("stories・web_checked・sources の形式または件数を確認してください。")
	}
	var statuses []reportStatus
	for _, entry := range entries {
		row := obj(entry)
		status := str(row["status"])
		name, err := cleanField(row, "name", 100)
		if err != nil || statusNames[status] == "" || arr(row["candidates"]) == nil {
			return "", 0, errors.New("収集結果の情報源形式が無効です。")
		}
		statuses = append(statuses, reportStatus{name, status, len(arr(row["candidates"])), checked[str(row["id"])]})
	}
	var stories []story
	var invalid []string
	for i, raw := range storiesInput {
		s, err := readStory(obj(raw), cfg, start, end)
		if err != nil {
			invalid = append(invalid, fmt.Sprintf("stories[%d]: %s", i, err))
		} else if s != nil {
			stories = append(stories, *s)
		}
	}
	if len(invalid) > 0 {
		return "", 0, errors.New("確認済み入力を修正してください。\n" + strings.Join(invalid[:min(len(invalid), 10)], "\n"))
	}
	directory, err := dir(filepath.Join(root, "reports"), true, 0755)
	if err != nil {
		return "", 0, err
	}
	lease, err := lock(filepath.Join(directory, ".publish.lock"), false)
	if err != nil {
		return "", 0, err
	}
	defer lease.Close()
	previous, err := history(directory)
	if err != nil {
		return "", 0, err
	}
	selected, hashes := selectStories(stories, cfg, previous)
	file := now.In(jst).Format("2006-01-02_150405")
	document := render(selected, hashes, statuses, start, end, now, batchID)
	for sequence := range 1000 {
		suffix := ""
		if sequence > 0 {
			suffix = fmt.Sprintf("_%03d", sequence)
		}
		path := filepath.Join(directory, file+suffix+".md")
		if err := atomicWrite(path, document, false); err == nil {
			return path, len(selected), nil
		} else if !os.IsExist(err) {
			return "", 0, err
		}
	}
	return "", 0, errors.New("同じ時刻の出力ファイルが多すぎます。")
}
