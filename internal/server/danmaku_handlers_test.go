package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"mooncast/internal/database"
)

func TestDanmakuPrefsAndBinding_DBAndHandlers(t *testing.T) {
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "danmaku_test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatal(err)
	}
	u1 := &database.User{Username: "alice", DisplayName: "Alice", PasswordHash: "hash1", Role: "user"}
	uid1, err := db.CreateUser(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	u1.ID = uid1
	u2 := &database.User{Username: "bob", DisplayName: "Bob", PasswordHash: "hash2", Role: "user"}
	uid2, err := db.CreateUser(ctx, u2)
	if err != nil {
		t.Fatal(err)
	}
	u2.ID = uid2

	auth := NewAuth(db)
	h := NewHandler(db, tmp, auth, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, slog.Default())
	router := NewRouter(h)

	// 1. 游客 GET /api/v1/danmaku/prefs 返回默认值（默认关闭、半屏、80%透明度、1.0字号与速度）
	req := httptest.NewRequest(http.MethodGet, "/api/v1/danmaku/prefs", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("guest GET prefs expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var guestResp struct {
		Code int                       `json:"code"`
		Data database.UserDanmakuPrefs `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &guestResp); err != nil {
		t.Fatal(err)
	}
	if guestResp.Data.Enabled || guestResp.Data.FontScale != 1.0 || guestResp.Data.Speed != 1.0 || guestResp.Data.Opacity != 0.8 || guestResp.Data.Area != 0.5 {
		t.Fatalf("unexpected default prefs: %+v", guestResp.Data)
	}

	// 2. 游客 PUT /api/v1/danmaku/prefs 必须返回 401
	req = httptest.NewRequest(http.MethodPut, "/api/v1/danmaku/prefs", bytes.NewBufferString(`{"enabled":true}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("guest PUT prefs expected 401, got %d", rec.Code)
	}

	// 3. 登录用户 Alice 保存并部分更新偏好，且超出边界的值应被自动钳制
	tok1, err := auth.IssueToken(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := auth.IssueToken(ctx, u2)
	if err != nil {
		t.Fatal(err)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/danmaku/prefs", bytes.NewBufferString(`{"enabled":true,"font_scale":2.5,"speed":0.1,"opacity":0.95,"area":0.75}`))
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: tok1})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("alice PUT prefs expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var aliceResp struct {
		Data database.UserDanmakuPrefs `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &aliceResp)
	if !aliceResp.Data.Enabled || aliceResp.Data.FontScale != 1.5 || aliceResp.Data.Speed != 0.5 || aliceResp.Data.Opacity != 0.95 || aliceResp.Data.Area != 0.75 {
		t.Fatalf("unexpected clamped prefs for alice: %+v", aliceResp.Data)
	}

	// 4. 部分更新（只切换 enabled=false）应保留其余设置不变
	req = httptest.NewRequest(http.MethodPut, "/api/v1/danmaku/prefs", bytes.NewBufferString(`{"enabled":false}`))
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: tok1})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("alice partial PUT failed: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &aliceResp)
	if aliceResp.Data.Enabled || aliceResp.Data.FontScale != 1.5 || aliceResp.Data.Area != 0.75 {
		t.Fatalf("partial PUT should keep other fields, got: %+v", aliceResp.Data)
	}

	// 5. 用户隔离：Bob 读到的仍是默认配置，绝不受 Alice 影响
	req = httptest.NewRequest(http.MethodGet, "/api/v1/danmaku/prefs", nil)
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: tok2})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var bobResp struct {
		Data database.UserDanmakuPrefs `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &bobResp)
	if bobResp.Data.Enabled || bobResp.Data.FontScale != 1.0 || bobResp.Data.Area != 0.5 {
		t.Fatalf("bob prefs polluted by alice: %+v", bobResp.Data)
	}

	// 6. danmaku_bindings 按用户隔离读写与解除绑定
	if err := db.UpsertDanmakuBinding(ctx, &database.DanmakuBinding{
		UserID:     uid1,
		MediaKey:   "lib:42",
		Provider:   "iqiyi",
		ExternalID: "5328486914190101",
		Title:      "狂飙",
		Year:       2023,
		OffsetSec:  1.5,
	}); err != nil {
		t.Fatal(err)
	}
	b1, err := db.GetDanmakuBinding(ctx, uid1, "lib:42")
	if err != nil || b1 == nil || b1.Provider != "iqiyi" || b1.OffsetSec != 1.5 {
		t.Fatalf("alice binding mismatch: %+v err=%v", b1, err)
	}
	b2, err := db.GetDanmakuBinding(ctx, uid2, "lib:42")
	if err != nil || b2 != nil {
		t.Fatalf("bob should not see alice binding: %+v", b2)
	}

	// DELETE /api/v1/danmaku/bind 解除绑定
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/danmaku/bind?media_key=lib:42", nil)
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: tok1})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unbind expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	b1After, _ := db.GetDanmakuBinding(ctx, uid1, "lib:42")
	if b1After != nil {
		t.Fatalf("expected binding deleted, got %+v", b1After)
	}
}

func TestNativeDanmakuPlayerContract(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "player.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := NewHandler(db, dir, NewAuth(db), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, slog.Default())
	if !h.danmakuEnabled(httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("built-in engine should be available without a configured URL")
	}
	if err := db.SetSetting(context.Background(), "danmu_enabled", "0"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/danmaku/load", bytes.NewBufferString(`{"title":"Demo","file_name":"Demo.S01E01.mkv"}`))
	rec := httptest.NewRecorder()
	h.loadDanmaku(rec, req)
	var result struct {
		Data struct {
			Enabled bool `json:"enabled"`
			Configured bool `json:"configured"`
			Comments []playerComment `json:"comments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data.Enabled || !result.Data.Configured || result.Data.Comments == nil || len(result.Data.Comments) != 0 {
		t.Fatalf("unexpected disabled response: %s", rec.Body)
	}
	if sourceKey("iqiyi", "42") == sourceKey("mango", "42") {
		t.Fatal("source identity must include platform")
	}
}
