package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"mooncast/internal/pan115"
)

func (h *Handler) Pan115() *pan115.Client { return h.pan115 }

func (h *Handler) requirePan115(w http.ResponseWriter) *pan115.Client {
	if h.pan115 == nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "115 客户端未初始化")
		return nil
	}
	return h.pan115
}

func (h *Handler) update115Cookie(w http.ResponseWriter, r *http.Request) {
	c := h.requirePan115(w)
	if c == nil {
		return
	}
	var body struct {
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	ck := strings.TrimSpace(body.Cookie)
	if ck == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "Cookie 不能为空")
		return
	}
	old := c.CurrentCookie()
	if err := c.SetCookie(r.Context(), ck); err != nil {
		writeAppErr(w, err)
		return
	}
	prof, err := c.GetAccountProfile(r.Context())
	if err != nil {
		_ = c.SetCookie(r.Context(), old)
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

func (h *Handler) get115Profile(w http.ResponseWriter, r *http.Request) {
	c := h.requirePan115(w)
	if c == nil {
		return
	}
	prof, err := c.GetAccountProfile(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

func (h *Handler) start115CookieQR(w http.ResponseWriter, r *http.Request) {
	c := h.requirePan115(w)
	if c == nil {
		return
	}
	res, err := c.StartCookieQRLogin(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) poll115CookieQR(w http.ResponseWriter, r *http.Request) {
	c := h.requirePan115(w)
	if c == nil {
		return
	}
	tok := r.URL.Query().Get("token")
	res, err := c.PollCookieQRLogin(r.Context(), tok)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
