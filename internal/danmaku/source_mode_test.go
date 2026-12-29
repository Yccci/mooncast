package danmaku

import (
	"context"
	"net/http"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type probeProvider struct {
	gotSource string
}

func (p *probeProvider) Name() string        { return "tencent" }
func (p *probeProvider) DisplayName() string { return "腾讯视频" }
func (p *probeProvider) Search(ctx context.Context, keyword string) ([]AnimeCandidate, error) {
	p.gotSource = danmakuSourceFromContext(ctx)
	return []AnimeCandidate{{Provider: "tencent", ExternalID: "1", Title: keyword, MediaType: "tv", Year: 2026}}, nil
}
func (p *probeProvider) ListEpisodes(context.Context, AnimeCandidate) ([]EpisodeCandidate, error) {
	return nil, nil
}
func (p *probeProvider) FetchComments(context.Context, EpisodeCandidate) ([]Comment, error) {
	return nil, nil
}

func TestSourceCatalogMatchesProviderLabels(t *testing.T) {
	seen := map[string]bool{}
	for _, info := range SourceCatalog() {
		if info.ID == "" || info.Label == "" || info.Group == "" {
			t.Fatalf("invalid source info: %+v", info)
		}
		if seen[info.ID] {
			t.Fatalf("duplicate source id: %s", info.ID)
		}
		seen[info.ID] = true
		if label := ProviderLabel(info.ID); label != info.Label {
			t.Fatalf("source %s label=%q, catalog=%q", info.ID, label, info.Label)
		}
	}
	for _, id := range []string{"tencent", "iqiyi", "youku", "bilibili", "mango", "animeko", "bahamut", "kan360", "aiyifan"} {
		if !seen[id] || !IsKnownSource(id) {
			t.Fatalf("missing known source %s", id)
		}
	}
	if IsKnownSource("unknown") {
		t.Fatal("unknown source should be rejected")
	}
}

func TestNormalizeSourceMode(t *testing.T) {
	cases := map[string]string{
		"direct":   SourceModeDirect,
		" DIRECT ": SourceModeDirect,
		"proxy":    SourceModeProxy,
		"":         SourceModeProxy,
		"weird":    SourceModeProxy,
	}
	for in, want := range cases {
		if got := NormalizeSourceMode(in); got != want {
			t.Fatalf("NormalizeSourceMode(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestSetSourceModesDefaultsAndCacheClear(t *testing.T) {
	s := &Service{}
	modes := s.SourceModes()
	if len(modes) != len(SourceCatalog()) {
		t.Fatalf("SourceModes size=%d, want %d", len(modes), len(SourceCatalog()))
	}
	for id, mode := range modes {
		if mode != SourceModeProxy {
			t.Fatalf("default mode[%s]=%q, want proxy", id, mode)
		}
	}
	s.scheduler.searches = map[string]searchEntry{"k": {}}
	s.scheduler.health = map[string]sourceHealth{"tencent": {failures: 2}}
	s.SetSourceModes(map[string]string{"aiyifan": "direct", "tencent": "direct"})
	modes = s.SourceModes()
	if modes["aiyifan"] != SourceModeDirect || modes["tencent"] != SourceModeDirect || modes["iqiyi"] != SourceModeProxy {
		t.Fatalf("unexpected modes: %+v", modes)
	}
	if s.scheduler.searches != nil || len(s.scheduler.health) != 0 {
		t.Fatal("source mode change must clear search cache and circuit breaker")
	}
	if !s.sourceUsesDirect("aiyifan") || s.sourceUsesDirect("iqiyi") || s.sourceUsesDirect("") {
		t.Fatal("sourceUsesDirect mismatch")
	}
}

func TestSourceRouteTransportChoosesByContextSource(t *testing.T) {
	s := &Service{}
	s.SetSourceModes(map[string]string{"aiyifan": "direct", "tencent": "proxy"})
	proxyHits, directHits := 0, 0
	noop := func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: http.StatusOK}, nil }
	tr := &sourceRouteTransport{
		svc:     s,
		proxied: roundTripFunc(func(req *http.Request) (*http.Response, error) { proxyHits++; return noop(req) }),
		direct:  roundTripFunc(func(req *http.Request) (*http.Response, error) { directHits++; return noop(req) }),
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if _, err := tr.RoundTrip(req.WithContext(withDanmakuSource(req.Context(), "aiyifan"))); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.RoundTrip(req.WithContext(withDanmakuSource(req.Context(), "tencent"))); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if directHits != 1 || proxyHits != 2 {
		t.Fatalf("direct=%d proxy=%d, want 1/2", directHits, proxyHits)
	}
}

func TestTestSourcesUsesScopedContext(t *testing.T) {
	p := &probeProvider{}
	s := &Service{providers: map[string]Provider{"tencent": p}}
	s.SetSourceModes(map[string]string{"tencent": "direct"})
	res := s.TestSources(context.Background(), []string{"tencent"})
	if len(res) != 1 {
		t.Fatalf("results=%d, want 1", len(res))
	}
	r := res[0]
	if r.ID != "tencent" || !r.OK || r.Mode != SourceModeDirect || r.Count != 1 || r.Label != "腾讯视频" {
		t.Fatalf("unexpected test result: %+v", r)
	}
	if p.gotSource != "tencent" {
		t.Fatalf("provider context source=%q, want tencent", p.gotSource)
	}
}
