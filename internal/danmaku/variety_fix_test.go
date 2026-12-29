package danmaku

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestVarietyChineseSegmentsAndCompanionColumns(t *testing.T) {
	// （一）（二）（三）（四）与 上/中/下 同样视为分段。
	for _, tc := range []struct {
		title string
		issue int
		seg   string
		kind  string
	}{
		{"第2期(四)：刘耀文被激励打头阵好勇", 2, "四", ""},
		{"第10期（二） 翟佳宁爆笑模仿AI舔狗行为", 10, "二", ""},
		{"第9期上：半决赛开启", 9, "上", ""},
		{"第7期上线", 7, "", ""},
		{"第1期TOP10：小奇炸场全场喊冠军", 1, "", "精选"},
		{"第2期好好玩公园：闭眼化妆", 2, "", "好好玩"},
		{"福利篇第2期上：地球团画画pk", 2, "上", "福利"},
		{"回顾特辑第1期下：地球团演技大赏", 1, "下", "回顾"},
		{"第5期赛前集结：小四爷赛前采访", 5, "", "赛前集结"},
		{"第5期离场之后：韩大狗炸场也没火", 5, "", "离场之后"},
		{"第3期豫见她们：鲁豫鸟鸟聊推理文学", 3, "", "豫见"},
		{"第12期加更 邓超不停给自己找活干", 12, "", "加更"},
		{"第1期 范丞丞粤语听懵王祖蓝", 1, "", ""},
	} {
		got := parseEdition(tc.title)
		if got.Issue != tc.issue || got.Segment != tc.seg || got.Kind != tc.kind {
			t.Errorf("%q -> issue=%d seg=%q kind=%q, want issue=%d seg=%q kind=%q", tc.title, got.Issue, got.Segment, got.Kind, tc.issue, tc.seg, tc.kind)
		}
	}

	pick := func(t *testing.T, req MatchRequest, eps []EpisodeCandidate) (EpisodeCandidate, bool) {
		t.Helper()
		eps2 := append([]EpisodeCandidate(nil), eps...)
		for i := range eps2 {
			eps2[i].EpisodeID = eps2[i].Title
		}
		return PickTargetEpisode(eps2, ParseMatchQuery(req))
	}

	// 喜剧之王单口季 第3季：每期拆成 (一)~(四)，同名纯享/合集必须让位。
	xiju := []EpisodeCandidate{
		{Title: "第1期(一) 林简七意识流", DurationSec: 2400},
		{Title: "第1期(二) 漆漆被爸爸辣评", DurationSec: 3834},
		{Title: "第1期(三) 多多调侃低精力", DurationSec: 2500},
		{Title: "第1期(四) 冠军之争", DurationSec: 3900},
		{Title: "第1期高分舞台纯享合集", DurationSec: 4000},
	}
	if ep, ok := pick(t, MatchRequest{Title: "喜剧之王单口季 第三季", FileName: "喜剧之王单口季 第3季 第1期(二).mp4", MediaType: "variety", Year: 2026}, xiju); !ok || ep.Title != "第1期(二) 漆漆被爸爸辣评" {
		t.Fatalf("chinese segment pick failed: ok=%v ep=%q", ok, ep.Title)
	}

	// 宇宙闪烁请注意 第2季：伴随栏目「今天宇宙闪烁了吗第N期」与「抢鲜」不得抢跑；
	// 裸请求缺少分段时宁可拒配，也不能错配到衍生节目。
	yuzhou := []EpisodeCandidate{
		{Title: "第2期(一)：徐艺洋让黄子韬展示舞蹈家底", DurationSec: 2389},
		{Title: "第2期(二)：刘耀文王鹤棣卷铺盖", DurationSec: 3229},
		{Title: "第2期(三)：黄子韬为兄弟独自走钢丝", DurationSec: 2441},
		{Title: "第2期抢鲜版上：徐艺洋淘汰黄子韬", DurationSec: 928},
		{Title: "今天宇宙闪烁了吗第2期：瞎掰王游戏重磅回顾", DurationSec: 1638},
	}
	if ep, ok := pick(t, MatchRequest{Title: "宇宙闪烁请注意 第2季", FileName: "宇宙闪烁请注意 第2季 第2期(三).mp4", MediaType: "variety", Year: 2026}, yuzhou); !ok || ep.Title != "第2期(三)：黄子韬为兄弟独自走钢丝" {
		t.Fatalf("yuzhou segment pick failed: ok=%v ep=%q", ok, ep.Title)
	}
	if ep, ok := pick(t, MatchRequest{Title: "宇宙闪烁请注意 第2季", MediaType: "variety", Year: 2026, Episode: 2}, yuzhou); ok {
		t.Fatalf("bare variety request must not fall into companion column: %q", ep.Title)
	}

	// 地球超新鲜 第二季：福利篇/回顾特辑/旅行日记与正片同号同段，正片必须胜出。
	dqx := []EpisodeCandidate{
		{Title: "福利篇第1期上：地球团唱跳卧底爆笑互踩", DurationSec: 2745},
		{Title: "回顾特辑第1期上：地球团演技大赏", DurationSec: 2272},
		{Title: "第1期上：爆笑开局！地球团连环整蛊郭京飞", DurationSec: 4947},
		{Title: "福利篇第1期下：地球团柠檬皇后追击战", DurationSec: 1473},
		{Title: "第1期下：卧底游戏", DurationSec: 4300},
	}
	if ep, ok := pick(t, MatchRequest{Title: "地球超新鲜 第二季", FileName: "地球超新鲜 第2季 第1期上.mp4", MediaType: "variety", Year: 2026}, dqx); !ok || !strings.HasPrefix(ep.Title, "第1期上") {
		t.Fatalf("dqx main episode lost to companion column: ok=%v ep=%q", ok, ep.Title)
	}
	if ep, ok := pick(t, MatchRequest{Title: "地球超新鲜 第二季", MediaType: "variety", Year: 2026, Episode: 1}, dqx); ok {
		t.Fatalf("bare dqx request should require segment, got %q", ep.Title)
	}

	// 脱口秀和Ta的朋友们 第3季：同期的 TOP10、好好玩公园、赛前集结、离场之后、豫见她们全部让位。
	talkshow := []EpisodeCandidate{
		{Title: "第1期上：脱口秀的夏天回归！", DurationSec: 6856},
		{Title: "第1期中：小奇“进化”小学生", DurationSec: 6935},
		{Title: "第1期下：技能五子棋编剧搞抽象", DurationSec: 8866},
		{Title: "第1期TOP10：小奇炸场全场喊冠军", DurationSec: 5955},
		{Title: "第1期好好玩公园：小奇趾压板搏斗", DurationSec: 2142},
		{Title: "第1期赛前集结：高寒组队赵越", DurationSec: 793},
		{Title: "第1期离场之后：首轮被快剪就算失败吗", DurationSec: 2195},
		{Title: "第1期豫见她们：鲁豫圆桌对谈", DurationSec: 5047},
	}
	if ep, ok := pick(t, MatchRequest{Title: "脱口秀和Ta的朋友们 第三季", FileName: "脱口秀和Ta的朋友们 第3季 第1期下.mp4", MediaType: "variety", Year: 2026}, talkshow); !ok || !strings.HasPrefix(ep.Title, "第1期下") {
		t.Fatalf("talkshow main episode pick failed: ok=%v ep=%q", ok, ep.Title)
	}
	if ep, ok := pick(t, MatchRequest{Title: "脱口秀和Ta的朋友们 第三季", MediaType: "variety", Year: 2026, Episode: 1}, talkshow); ok {
		t.Fatalf("bare talkshow request must not pick companion column: %q", ep.Title)
	}
}

func TestTitleSpecialEditionIsSoftHint(t *testing.T) {
	eps := []EpisodeCandidate{
		{Title: "第1期上 邓超陈赫癫狂式唱山歌", DurationSec: 3632},
		{Title: "第2期下 鹿晗飙高音", DurationSec: 5000},
		{Title: "特别篇：幕后花絮", DurationSec: 900},
	}
	// 作品名带「特别篇」不得把整部正片判成 edition_mismatch；
	// 文件名已给出普通正片的集数/分段时，作品名里的版本词直接忽略，正片命中。
	req := MatchRequest{Title: "哈哈哈哈哈 特别篇", FileName: "哈哈哈哈哈 第6季 第1期上.mp4", MediaType: "variety", Year: 2026, Episode: 1}
	pq := ParseMatchQuery(req)
	if pq.softKind || pq.edition.Kind != "" {
		t.Fatalf("file edition should win over title word: %+v soft=%v", pq.edition, pq.softKind)
	}
	if ep, ok := PickTargetEpisode(eps, pq); !ok || ep.Title != "第1期上 邓超陈赫癫狂式唱山歌" {
		t.Fatalf("title special word blocked main episode: ok=%v ep=%q", ok, ep.Title)
	}
	// 单段正片且作品名带特别篇：没有对应特别篇时软性回退到正片。
	req = MatchRequest{Title: "哈哈哈哈哈 第6季", FileName: "哈哈哈哈哈 第6季 特别篇.mp4", MediaType: "variety", Year: 2026}
	pq = ParseMatchQuery(req)
	if pq.softKind || pq.edition.Kind != "特别篇" {
		t.Fatalf("file kind should be hard: %+v", pq.edition)
	}
	if ep, ok := PickTargetEpisode(eps, pq); ok && !strings.HasPrefix(ep.Title, "特别篇") {
		t.Fatalf("hard special file matched main episode: %q", ep.Title)
	}
	// 单段正片且作品名带特别篇：没有对应特别篇时软性回退到正片。
	single := []EpisodeCandidate{{Title: "第3期：正片", EpisodeNum: 3, DurationSec: 4000}}
	pq = ParseMatchQuery(MatchRequest{Title: "某某综艺 特别篇", MediaType: "variety", Year: 2026, Episode: 3})
	if ep, ok := PickTargetEpisode(single, pq); !ok || ep.Title != "第3期：正片" {
		t.Fatalf("soft kind should fall back to main episode: ok=%v ep=%q", ok, ep.Title)
	}
}

func TestPickEditionDurationTieBreak(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{Title: "某综艺", MediaType: "variety", Year: 2026, Episode: 1, FileName: "某综艺 第1期.mp4"})
	// 同号同分同无版本标签时，唯一且明显更长的条目视为正片。
	eps := []EpisodeCandidate{
		{Title: "第1期：正片", DurationSec: 5200},
		{Title: "第1期：重播片段", DurationSec: 700},
	}
	if ep, ok := PickTargetEpisode(eps, pq); !ok || ep.DurationSec != 5200 {
		t.Fatalf("longest tie break failed: ok=%v ep=%+v", ok, ep)
	}
	// 片长接近或缺失仍保持打平拒配，避免猜错版本。
	eps = []EpisodeCandidate{
		{Title: "第1期：版本A", DurationSec: 5200},
		{Title: "第1期：版本B", DurationSec: 5190},
	}
	if _, ok := PickTargetEpisode(eps, pq); ok {
		t.Fatal("near tie must still be rejected")
	}
}

func TestImplicitTrailingSeasonNormalization(t *testing.T) {
	for _, tc := range []struct {
		name      string
		req       MatchRequest
		cand      AnimeCandidate
		wantMatch bool
	}{
		{"trailing digit vs explicit season", MatchRequest{Title: "喜人奇妙夜3", MediaType: "variety", Year: 2026, Episode: 1},
			AnimeCandidate{Provider: "tencent", Title: "喜人奇妙夜 第3季", MediaType: "variety", Year: 2026, EpisodeCount: 10}, true},
		{"another trailing digit", MatchRequest{Title: "一饭封神2", MediaType: "variety", Year: 2026, Episode: 1},
			AnimeCandidate{Provider: "tencent", Title: "一饭封神 第2季", MediaType: "variety", Year: 2026, EpisodeCount: 10}, true},
		{"explicit season vs candidate trailing digit", MatchRequest{Title: "喜人奇妙夜 第三季", MediaType: "variety", Year: 2026, Episode: 1},
			AnimeCandidate{Provider: "tencent", Title: "喜人奇妙夜3", MediaType: "variety", Year: 2026, EpisodeCount: 10}, true},
		{"season without suffix must not match prev season", MatchRequest{Title: "恋爱兄妹2", MediaType: "variety", Year: 2026, Episode: 1},
			AnimeCandidate{Provider: "tencent", Title: "恋爱兄妹", MediaType: "variety", Year: 2025, EpisodeCount: 10}, false},
		{"movie sequel untouched", MatchRequest{Title: "流浪地球2", MediaType: "movie", Year: 2023},
			AnimeCandidate{Provider: "iqiyi", Title: "流浪地球", MediaType: "movie", Year: 2019}, false},
		{"mismatched explicit season still rejected", MatchRequest{Title: "喜人奇妙夜3", MediaType: "variety", Year: 2026, Episode: 1},
			AnimeCandidate{Provider: "tencent", Title: "喜人奇妙夜 第2季", MediaType: "variety", Year: 2024, EpisodeCount: 10}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pq := ParseMatchQuery(tc.req)
			score, reject := candidateConfidence(pq, tc.cand)
			matched := reject == "" && score >= 70
			if matched != tc.wantMatch {
				t.Fatalf("score=%d reject=%q matched=%v want=%v", score, reject, matched, tc.wantMatch)
			}
		})
	}
}

func TestSearchTermsPreservePunctuation(t *testing.T) {
	pq := ParseMatchQuery(MatchRequest{Title: "奔跑吧·大湾区篇", MediaType: "variety", Year: 2026, Episode: 1})
	terms := searchTerms(pq)
	found := false
	for _, term := range terms {
		if term == "奔跑吧·大湾区篇" {
			found = true
		}
	}
	if !found {
		t.Fatalf("raw punctuation term lost: %q", terms)
	}

	// 第一个词搜不到时，必须继续用保留标点的原始写法命中候选。
	var tried []string
	good := scriptedProvider{
		name: "good",
		onSearch: func(term string) {
			tried = append(tried, term)
		},
		search: func(term string) []AnimeCandidate {
			if term != "奔跑吧·大湾区篇" {
				return nil
			}
			return []AnimeCandidate{{Provider: "good", ExternalID: "two", Title: "奔跑吧·大湾区篇", MediaType: "variety", Year: 2026, EpisodeCount: 12}}
		},
		eps:      []EpisodeCandidate{{EpisodeNum: 2, EpisodeID: "two", Title: "第2期", DurationSec: 1200}},
		comments: func() []Comment { return scriptedComments("v", 120, 1100) },
	}
	s := &Service{providers: map[string]Provider{"good": good}}
	req := MatchRequest{Title: "奔跑吧·大湾区篇", MediaType: "variety", Year: 2026, Episode: 2, DurationSec: 1200}
	pq = ParseMatchQuery(req)
	w, had := s.matchTracks(context.Background(), seriesIdentity(pq, req), pq, req)
	if !had || w == nil || w.cand.Provider != "good" || len(tried) < 2 {
		t.Fatalf("punctuation fallback failed: terms=%v had=%v winner=%v", tried, had, w != nil)
	}
}

func TestKan360SearchRetriesTransientEmpty(t *testing.T) {
	valid := `{"code":0,"msg":"ok","data":{"longData":{"rows":[{"titleTxt":"奔跑吧·大湾区篇","year":"2026","cat_name":"综艺","cat_id":"3","en_id":"Yc5qbnN38JM2DD","playlinks":{"qq":"https://v.qq.com/x/cover/abc.html"}}]}}}`
	empty := `{"code":0,"msg":"ok","data":{"longData":[]}}`
	calls := 0
	hc := &http.Client{Transport: animeTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		body := empty
		if calls >= 2 {
			body = valid
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	cands, err := SearchKan360(context.Background(), hc, "奔跑吧·大湾区篇")
	if err != nil || len(cands) != 1 || cands[0].Provider != "tencent" || calls != 2 {
		t.Fatalf("retry after empty longData failed: err=%v cands=%+v calls=%d", err, cands, calls)
	}

	// 真正无结果：空数组不再被当成 JSON 解析错误，也不触发上层熔断。
	calls = 0
	hc = &http.Client{Transport: animeTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(empty))}, nil
	})}
	cands, err = SearchKan360(context.Background(), hc, "不存在的节目")
	if err != nil || len(cands) != 0 || calls != 3 {
		t.Fatalf("genuine empty should return nil,nil after bounded retries: err=%v cands=%d calls=%d", err, len(cands), calls)
	}

	// 全部失败才向上返回错误（保留熔断语义）。
	hc = &http.Client{Transport: animeTransport(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("network down")
	})}
	if _, err := SearchKan360(context.Background(), hc, "任意"); err == nil {
		t.Fatal("expected error when every attempt fails")
	}
}
