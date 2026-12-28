package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDanmakuLoadUnconfiguredReturnsEmptyJSON(t *testing.T) {
	_, _, _, router, _, _ := setupV163TestServer(t, false)
	rec := doJSONReq(router, http.MethodPost, "/api/v1/danmaku/load", "", `{"title":"庆余年","file_name":"庆余年.S01E01.mkv"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var wrap struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wrap); err != nil {
		t.Fatal(err)
	}
	if wrap.Code != 0 {
		t.Fatalf("code %d", wrap.Code)
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "ass") {
		t.Fatal("response must not mention ASS")
	}
	var data map[string]any
	if err := json.Unmarshal(wrap.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["enabled"] != false {
		t.Fatalf("enabled: %v", data["enabled"])
	}
	comments, ok := data["comments"].([]any)
	if !ok {
		t.Fatalf("comments should be array: %s", wrap.Data)
	}
	if len(comments) != 0 {
		t.Fatalf("comments: %v", comments)
	}
}

func TestDanmakuStatusGuestOK(t *testing.T) {
	_, _, _, router, _, _ := setupV163TestServer(t, false)
	rec := doJSONReq(router, http.MethodGet, "/api/v1/danmaku/status", "", "")
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
}

func TestDanmakuAdminSettingsAndPlayerLoadJSON(t *testing.T) {
	var commentPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/match") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"isMatched": true,
				"matches": []map[string]any{{
					"episodeId":    10001,
					"animeTitle":   "庆余年",
					"episodeTitle": "S01E01",
				}},
			})
			return
		}
		commentPath = r.URL.Path + "?" + r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"comments": []map[string]any{
				{"p": "0.8,1,16777215", "m": "范闲来了"},
			},
		})
	}))
	t.Cleanup(upstream.Close)

	db, _, _, router, adminTok, _ := setupV163TestServer(t, false)
	save := doJSONReq(router, http.MethodPut, "/api/v1/settings", adminTok, fmt.Sprintf(
		`{"danmu_enabled":true,"danmu_api_base":%q,"danmu_api_token":"87654321"}`, upstream.URL,
	))
	if save.Code != 200 {
		t.Fatalf("save settings %d %s", save.Code, save.Body.String())
	}
	base, _ := db.GetSetting(context.Background(), "danmu_api_base")
	if base != strings.TrimRight(upstream.URL, "/") && !strings.Contains(upstream.URL, strings.TrimSpace(base)) {
		// stored as trimmed URL
		if strings.TrimSpace(base) == "" {
			t.Fatalf("danmu_api_base not saved")
		}
	}

	android := doJSONReq(router, http.MethodPost, "/api/v1/danmaku/load", "", `{"title":"庆余年","file_name":"庆余年.S01E01.mkv"}`)
	desktop := doJSONReq(router, http.MethodPost, "/api/v1/danmaku/load", "", `{"title":"庆余年","file_name":"庆余年.S01E01.mkv"}`)
	if android.Code != 200 || desktop.Code != 200 {
		t.Fatalf("load android=%d desktop=%d", android.Code, desktop.Code)
	}
	for _, rec := range []*httptest.ResponseRecorder{android, desktop} {
		if strings.Contains(strings.ToLower(rec.Body.String()), "ass") {
			t.Fatalf("ASS leaked: %s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "范闲来了") {
			t.Fatalf("missing comment json: %s", rec.Body.String())
		}
	}
	if !strings.Contains(commentPath, "format=json") || strings.Contains(strings.ToLower(commentPath), "ass") {
		t.Fatalf("upstream comment path = %q", commentPath)
	}
}

func TestDanmakuLoadUsesLibrarySearchName(t *testing.T) {
	var matchNames []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/match") {
			var body struct {
				FileName string `json:"fileName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			matchNames = append(matchNames, body.FileName)
			title, episode := "流浪地球", "正片"
			if body.FileName == "庆余年 第1集" { title, episode = "庆余年", "第1集" }
			_ = json.NewEncoder(w).Encode(map[string]any{
				"isMatched": true,
				"matches": []map[string]any{{
					"episodeId":    10001,
					"animeTitle":   title,
					"episodeTitle": episode,
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count":    1,
			"comments": []map[string]any{{"p": "1,1,16777215", "m": "ok"}},
		})
	}))
	t.Cleanup(upstream.Close)

	_, _, _, router, adminTok, _ := setupV163TestServer(t, false)
	save := doJSONReq(router, http.MethodPut, "/api/v1/settings", adminTok, fmt.Sprintf(
		`{"danmu_enabled":true,"danmu_api_base":%q,"danmu_api_token":"tok"}`, upstream.URL,
	))
	if save.Code != 200 {
		t.Fatalf("save settings %d %s", save.Code, save.Body.String())
	}

	tv := doJSONReq(router, http.MethodPost, "/api/v1/danmaku/load", "", `{"title":"庆余年","file_name":"01.mkv"}`)
	movie := doJSONReq(router, http.MethodPost, "/api/v1/danmaku/load", "", `{"title":"流浪地球 豆瓣评分：7.9 蓝光珍藏版","file_name":"4K.mkv"}`)
	if tv.Code != 200 || movie.Code != 200 {
		t.Fatalf("load tv=%d movie=%d", tv.Code, movie.Code)
	}
	if len(matchNames) < 2 {
		t.Fatalf("match names: %v", matchNames)
	}
	if matchNames[0] != "庆余年 第1集" {
		t.Fatalf("tv fileName = %q, want 庆余年 第1集", matchNames[0])
	}
	if matchNames[1] != "流浪地球" {
		t.Fatalf("movie fileName = %q, want 流浪地球", matchNames[1])
	}
}

func TestDanmakuConnectionAdminOnlyAndUnsavedSettings(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/saved-secret/api/v2/match" {
			http.Error(w, "wrong endpoint", http.StatusNotFound)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["matchMode"] != "fileNameOnly" || body["match_mode"] != "fileNameOnly" {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success":true,"errorCode":0,"isMatched":false,"matches":[]any{}})
	}))
	defer upstream.Close()
	db, _, _, router, adminTok, userTok := setupV163TestServer(t, false)
	if err := db.SetSetting(context.Background(), "danmu_api_token", "saved-secret"); err != nil { t.Fatal(err) }
	path := "/api/v1/settings/danmaku/test"
	body := fmt.Sprintf("{\"base\":%q,\"token\":\"\"}", upstream.URL)
	for _, token := range []string{"",userTok} {
		rec := doJSONReq(router,http.MethodPost,path,token,body)
		if rec.Code != 401 && rec.Code != 403 { t.Fatalf("unauthorized status=%d body=%s",rec.Code,rec.Body.String()) }
	}
	rec := doJSONReq(router,http.MethodPost,path,adminTok,body)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "\"ok\":true") || !strings.Contains(rec.Body.String(), "\"http_status\":200") || strings.Contains(rec.Body.String(),"saved-secret") {
		t.Fatalf("test result: %d %s",rec.Code,rec.Body.String())
	}
	saved, _ := db.GetSetting(context.Background(), "danmu_api_base")
	if saved != "" { t.Fatalf("test unexpectedly persisted base: %q", saved) }
}
