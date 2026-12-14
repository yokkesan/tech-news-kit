package news

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (e editor) listReports(w http.ResponseWriter, _ *http.Request) {
	names, err := reportNames(e.root)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, names)
}

func reportResponse(name string, data []byte) object {
	body, _ := splitReport(string(data))
	return object{"name": name, "markdown": body, "revision": sha(data)}
}

func (e editor) getReport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	_, data, err := storedReport(e.root, name)
	if err != nil {
		apiError(w, http.StatusNotFound, err)
		return
	}
	writeAPI(w, http.StatusOK, reportResponse(name, data))
}

func (e editor) saveReport(w http.ResponseWriter, r *http.Request) {
	var input struct{ Markdown, Revision string }
	if !apiInput(w, r, &input, 6*maxInput+256) {
		return
	}
	name := r.PathValue("name")
	data, err := saveEditedReport(e.root, name, input.Markdown, input.Revision)
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	writeAPI(w, http.StatusOK, reportResponse(name, data))
}

func (e editor) submitReport(w http.ResponseWriter, r *http.Request) {
	var input struct{ Revision string }
	if !apiInput(w, r, &input, 1024) {
		return
	}
	if !digestPattern.MatchString(input.Revision) {
		apiError(w, http.StatusBadRequest, errors.New("レポートの更新情報が無効です。"))
		return
	}
	cfg, err := loadSettings(e.root)
	var message bytes.Buffer
	if err == nil {
		err = cfg.Automation.validate()
	}
	if err == nil {
		err = publishReport(e.root, cfg.Automation, r.PathValue("name"), input.Revision, &message)
	}
	if err != nil {
		apiError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeAPI(w, http.StatusOK, object{"message": strings.TrimSpace(message.String())})
}

func (e editor) generate(w http.ResponseWriter, r *http.Request) {
	var input struct{ Day string }
	if !apiInput(w, r, &input, 1024) {
		return
	}
	if !validDay(input.Day) {
		apiError(w, http.StatusBadRequest, errors.New("有効な収集日を選んでください。"))
		return
	}
	cfg, err := loadSettings(e.root)
	if err == nil {
		err = cfg.Automation.validate()
	}
	var result batchResult
	var details bytes.Buffer
	if err == nil {
		var sources []source
		sources, err = loadSources(e.root, cfg)
		if err == nil {
			result, err = generateBatch(e.root, cfg, sources, time.Now().In(jst), input.Day, &details)
		}
	}
	if err != nil {
		var status commandStatus
		if errors.As(err, &status) && status.code == 0 {
			apiError(w, http.StatusUnprocessableEntity, errors.New("指定日の利用可能な収集データがありません。収集状況を確認してください。"))
			return
		}
		if details.Len() > 0 {
			_, _ = e.log.Write(details.Bytes())
			if text := strings.TrimSpace(details.String()); text != "" {
				err = errors.New(text + "\n" + err.Error())
			}
		}
		apiError(w, http.StatusUnprocessableEntity, err)
		return
	}
	name := filepath.Base(result.report)
	_, data, err := storedReport(e.root, name)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	response := reportResponse(name, data)
	response["created"] = result.created
	writeAPI(w, http.StatusOK, response)
}

func (e editor) readReport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validReportName(name) {
		apiError(w, http.StatusBadRequest, errors.New("レポート名が無効です。"))
		return
	}
	cfg, err := loadSettings(e.root)
	var message bytes.Buffer
	if err == nil {
		err = (invocation{target: name}).read(e.root, cfg, &message)
	}
	if err != nil {
		apiError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeAPI(w, http.StatusOK, object{"message": strings.TrimSpace(message.String())})
}

func (e editor) stop(w http.ResponseWriter, _ *http.Request) {
	var message bytes.Buffer
	if err := (invocation{command: "stop"}).run(e.root, time.Now(), &message, e.log); err != nil {
		apiError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeAPI(w, http.StatusOK, object{"message": strings.TrimSpace(message.String())})
}

type collectionRow struct {
	Day    string `json:"day"`
	Count  *int64 `json:"count"`
	Status string `json:"status"`
}

func collectionState(receipts []any) string {
	failed, incomplete := 0, false
	for _, value := range receipts {
		switch str(obj(value)["status"]) {
		case "failed":
			failed++
		case "ok":
		default:
			incomplete = true
		}
	}
	switch {
	case len(receipts) == 0:
		return "未確認"
	case failed == len(receipts):
		return "取得失敗"
	case failed > 0 || incomplete:
		return "一部取得"
	default:
		return "収集済み"
	}
}

func (e editor) summaries() (string, error) {
	return dir(filepath.Join(e.root, "summaries"), false, 0)
}

func (e editor) listCollections(w http.ResponseWriter, _ *http.Request) {
	directory, err := e.summaries()
	var paths []string
	if err == nil {
		paths, err = existingFiles(directory, "", dayFile)
	}
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	rows := map[string]collectionRow{}
	for _, path := range paths {
		var summary object
		day := stem(path)
		if !validDay(day) {
			continue
		}
		if err := readJSON(path, &summary); err != nil {
			apiError(w, http.StatusInternalServerError, err)
			return
		}
		row := collectionRow{Day: day, Status: collectionState(arr(summary["sources"]))}
		if count, ok := integerValue(summary["candidate_count"]); ok {
			row.Count = &count
		}
		rows[day] = row
	}
	cfg, err := loadSettings(e.root)
	if err == nil && cfg.Automation.validate() == nil {
		a := cfg.Automation
		if commit, err := snapshotCommit(e.root, a, false); err == nil {
			if names, err := gitCall(e.root, a, "ls-tree", "-z", "--name-only", commit+":data"); err == nil {
				for _, name := range strings.Split(string(names), "\x00") {
					if day := strings.TrimSuffix(name, ".json"); dayFile.MatchString(name) && validDay(day) && rows[day].Day == "" {
						rows[day] = collectionRow{Day: day, Status: "詳細で確認"}
					}
				}
			}
		}
	}
	list := make([]collectionRow, 0, len(rows))
	for _, row := range rows {
		list = append(list, row)
	}
	slices.SortFunc(list, func(a, b collectionRow) int { return strings.Compare(b.Day, a.Day) })
	writeAPI(w, http.StatusOK, list)
}

func (e editor) collectionDetails(w http.ResponseWriter, r *http.Request) {
	day := r.PathValue("day")
	if !validDay(day) {
		apiError(w, http.StatusBadRequest, errors.New("収集日が無効です。"))
		return
	}
	directory, err := e.summaries()
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	name := day + ".json"
	var summary object
	summaryErr := readJSON(filepath.Join(directory, name), &summary)
	response := object{"day": day, "summary": summary}
	cfg, err := loadSettings(e.root)
	if err == nil {
		err = cfg.Automation.validate()
	}
	var snapshot object
	if err == nil {
		a := cfg.Automation
		var commit string
		commit, err = snapshotCommit(e.root, a, false)
		if err == nil {
			var data []byte
			data, err = gitCall(e.root, a, "cat-file", "blob", commit+":data/"+name)
			if err == nil {
				err = decode(data, &snapshot)
			}
			if err == nil {
				response["collection"], err = readSnapshot(snapshot, name, time.Now().In(jst))
			}
		}
	}
	if err != nil {
		if summaryErr != nil {
			apiError(w, http.StatusNotFound, errors.New("収集データが見つかりません。「収集ブランチを更新」を実行してください。"))
			return
		}
		response["message"] = "候補記事を表示するには収集ブランチを更新してください。"
	} else {
		response["attempt"] = snapshot["last_attempt"]
	}
	writeAPI(w, http.StatusOK, response)
}

func (e editor) refreshCollections(w http.ResponseWriter, _ *http.Request) {
	lease, err := workspaceLease(e.root, "refresh-collection.lock")
	if err != nil {
		apiError(w, http.StatusConflict, errors.New("収集データを更新中です。"))
		return
	}
	defer lease.Close()
	cfg, err := loadSettings(e.root)
	if err == nil {
		err = cfg.Automation.validate()
	}
	if err == nil {
		_, err = snapshotCommit(e.root, cfg.Automation, true)
	}
	if err != nil {
		apiError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeAPI(w, http.StatusOK, object{"message": "収集ブランチを更新しました。"})
}

type editorSettings struct {
	Hours      int    `json:"hours"`
	Stories    int    `json:"stories"`
	Importance string `json:"importance"`
	Voice      string `json:"voice"`
	Rate       int    `json:"rate"`
	Revision   string `json:"revision"`
}

func settingsResponse(data []byte) (editorSettings, error) {
	var cfg settings
	if err := decode(data, &cfg); err != nil {
		return editorSettings{}, err
	}
	return editorSettings{cfg.Hours, cfg.Stories, cfg.Importance, cfg.Speech.Voice, cfg.Speech.Rate, sha(data)}, nil
}

func (e editor) getSettings(w http.ResponseWriter, _ *http.Request) {
	data, err := readText(filepath.Join(e.root, "config/settings.json"))
	if err == nil {
		var response editorSettings
		response, err = settingsResponse(data)
		if err == nil {
			writeAPI(w, http.StatusOK, response)
			return
		}
	}
	apiError(w, http.StatusInternalServerError, err)
}

func (e editor) saveSettings(w http.ResponseWriter, r *http.Request) {
	var input editorSettings
	if !apiInput(w, r, &input, 4096) {
		return
	}
	input.Voice = strings.TrimSpace(input.Voice)
	if !between(input.Hours, 1, 720) || !between(input.Stories, 1, 50) ||
		!slices.Contains([]string{"medium", "high"}, input.Importance) || !between(input.Rate, 90, 360) ||
		clean(input.Voice, 100) != input.Voice || input.Voice == "" || !digestPattern.MatchString(input.Revision) {
		apiError(w, http.StatusBadRequest, errors.New("設定値または更新情報を確認してください。"))
		return
	}
	lease, err := workspaceLease(e.root, "editor-settings.lock")
	if err != nil {
		apiError(w, http.StatusConflict, errRevision)
		return
	}
	defer lease.Close()
	path := filepath.Join(e.root, "config/settings.json")
	current, err := readText(path)
	if err == nil && sha(current) != input.Revision {
		err = errRevision
	}
	var raw object
	if err == nil {
		err = decode(current, &raw)
		if err == nil && raw == nil {
			err = errors.New("settings.json の形式を確認してください。")
		}
	}
	if err == nil {
		raw["lookback_hours"], raw["max_stories"], raw["minimum_importance"] = input.Hours, input.Stories, input.Importance
		speech := obj(raw["speech"])
		if speech == nil {
			speech = object{}
			raw["speech"] = speech
		}
		speech["voice"], speech["rate"] = input.Voice, input.Rate
		var data []byte
		data, err = jsonBytes(raw)
		if err == nil {
			if target, statErr := os.Lstat(path); statErr != nil || !target.Mode().IsRegular() {
				err = errors.New("設定ファイルを確認してください。")
			} else {
				err = atomicWrite(path, data, true)
			}
		}
		if err == nil {
			input.Revision = sha(data)
			writeAPI(w, http.StatusOK, input)
			return
		}
	}
	apiError(w, http.StatusInternalServerError, err)
}
