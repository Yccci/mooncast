package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mooncast/internal/pansou"
)

func TestSearchProgressStream(t *testing.T) {
	w := httptest.NewRecorder()
	stream, ok := newSearchProgressStream(w)
	if !ok { t.Fatal("stream unavailable") }
	stream.progress(pansou.SearchProgress{Stage:"search"})
	stream.progress(pansou.SearchProgress{Stage:"check", Total:20, Checked:8, Valid:5, Invalid:1})
	stream.progress(pansou.SearchProgress{Stage:"organize"})
	writeJSON(stream, http.StatusOK, map[string]any{"items":[]string{"result"}})
	stream.finish()
	if !w.Flushed || !strings.Contains(w.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatal("missing streaming headers or flush")
	}
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines)!=4 { t.Fatalf("unexpected events: %s",w.Body.String()) }
	for i, stage := range []string{"search","check","organize"} {
		var event struct { Type string; Progress pansou.SearchProgress }
		if err:=json.Unmarshal([]byte(lines[i]),&event); err!=nil || event.Type!="progress" || event.Progress.Stage!=stage { t.Fatalf("event %d: %s",i,lines[i]) }
	}
	var final struct { Type string; Status int; Response json.RawMessage }
	if err:=json.Unmarshal([]byte(lines[3]),&final);err!=nil || final.Type!="result" || final.Status!=200 || !json.Valid(final.Response) {
		t.Fatalf("invalid result: %s",lines[3])
	}
}

func TestSearchProgressStreamError(t *testing.T) {
	w:=httptest.NewRecorder()
	stream,ok:=newSearchProgressStream(w)
	if !ok { t.Fatal("stream unavailable") }
	stream.progress(pansou.SearchProgress{Stage:"search"})
	writeJSONError(stream,http.StatusTooManyRequests,"search_busy","busy")
	stream.finish()
	lines:=strings.Split(strings.TrimSpace(w.Body.String()),"\n")
	var event struct { Type string; Status int }
	if len(lines)!=2 {t.Fatal(w.Body.String())}
	if err:=json.Unmarshal([]byte(lines[1]),&event);err!=nil || event.Type!="result" || event.Status!=429 {t.Fatal(lines[1])}
}
