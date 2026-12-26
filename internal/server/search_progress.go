package server

import (
	"bytes"
	"encoding/json"
	"net/http"

	"mooncast/internal/pansou"
)

// Only the opt-in TV request streams. The ordinary JSON endpoint is unchanged.
// Errors after streaming starts carry their original HTTP status in the final event.
type searchProgressStream struct {
	http.ResponseWriter
	flusher http.Flusher
	header http.Header
	status int
	body bytes.Buffer
}

func newSearchProgressStream(w http.ResponseWriter) (*searchProgressStream, bool) {
	f, ok := w.(http.Flusher)
	if !ok { return nil, false }
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	return &searchProgressStream{ResponseWriter:w, flusher:f, header:make(http.Header), status:200}, true
}

func (s *searchProgressStream) Header() http.Header { return s.header }
func (s *searchProgressStream) WriteHeader(status int) { s.status = status }
func (s *searchProgressStream) Write(p []byte) (int,error) { return s.body.Write(p) }

func (s *searchProgressStream) progress(p pansou.SearchProgress) {
	_ = json.NewEncoder(s.ResponseWriter).Encode(map[string]any{"type":"progress","progress":p})
	s.flusher.Flush()
}

func (s *searchProgressStream) finish() {
	if s.body.Len() == 0 { return }
	payload := json.RawMessage(bytes.TrimSpace(s.body.Bytes()))
	if !json.Valid(payload) { return }
	_ = json.NewEncoder(s.ResponseWriter).Encode(map[string]any{"type":"result","status":s.status,"response":payload})
	s.flusher.Flush()
}
