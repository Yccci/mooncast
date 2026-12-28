package danmaku

import "testing"

func TestMatchIdentityAndCandidateSelection(t *testing.T) {
	for _, tc:=range []struct{title,file,query string;season,episode int}{
		{"现在就出发 第四季","2026.11.21.第7期上：泰国限定皮肤上线，沈腾变沈公公？.mkv","现在就出发 第四季 第7期上",4,7},
		{"现在就出发 第四季","第7期下.mkv","现在就出发 第四季 第7期下",4,7},
		{"庆余年 第二季","第12集.mkv","庆余年.S02E12",2,12},
		{"凡人修仙传","第168集.mkv","凡人修仙传 第168集",0,168},
		{"流浪地球 2","4K.mkv","流浪地球 2",0,0},
	} {
		s,e:=episodeFromNames(tc.file,tc.title)
		if s!=tc.season||e!=tc.episode {t.Errorf("%s: season=%d episode=%d",tc.title,s,e)}
		if q:=buildMatchFileName(tc.title,tc.file);q!=tc.query {t.Errorf("%s query=%q want=%q",tc.title,q,tc.query)}
	}
	id:=makeMatchIdentity("现在就出发 第四季","第7期上.mkv")
	hit:=func(n int64,title,ep string)matchHit{return matchHit{EpisodeID:n,AnimeTitle:title,EpisodeTitle:ep}}
	wrong:=[]matchHit{
		hit(1,"现在就出发 第一季","第7期上"),
		hit(2,"现在就出发 第四季","第3期上"),
		hit(3,"现在就出发 第四季","第7期下"),
		hit(4,"现在就出发 第四季","第7期"),
		hit(5,"现在就出发","第7期上"),
		hit(6,"现在就出发 第四季","第7期上 加更"),
	}
	if got:=chooseMatch(id,wrong);got.EpisodeID!=0 {t.Fatalf("wrong match accepted: %+v",got)}
	correct:=hit(7,"现在就出发 第四季(2026)【综艺】from tencent","【qq】 第7期上")
	if got:=chooseMatch(id,append(wrong,correct));got.EpisodeID!=7 {t.Fatalf("correct match rejected: %+v",got)}
	if got:=chooseMatch(id,[]matchHit{correct,hit(8,correct.AnimeTitle,correct.EpisodeTitle)});got.EpisodeID!=0 {t.Fatal("ambiguous match accepted")}
	movie:=makeMatchIdentity("流浪地球 2","4K.mkv")
	if got:=chooseMatch(movie,[]matchHit{hit(10,"流浪地球","正片"),hit(11,"流浪地球2","正片")});got.EpisodeID!=11 {t.Fatalf("movie sequel match=%+v",got)}
}

func TestIdentityTitleAdjacentProviderMetadata(t *testing.T) {
	for _, title := range []string{
		"现在就出发 第四季(2026)【综艺】from tencent",
		"现在就出发 第四季【综艺】from tencent",
		"现在就出发 第四季(2026)from tencent",
		"现在就出发 第四季 from tencent",
		"现在就出发 第四季",
	} {
		if got := identityTitle(title); got != "现在就出发" {
			t.Errorf("identityTitle(%q) = %q", title, got)
		}
	}
}


func TestEvaluateMatchCandidatesReportsRejectionReasons(t *testing.T) {
	id := makeMatchIdentity("现在就出发 第四季", "2026.11.21.第7期上.mkv")
	candidates := []matchHit{
		{EpisodeID: 1, AnimeTitle: "现在就出发 第一季", EpisodeTitle: "第7期上"},
		{EpisodeID: 2, AnimeTitle: "现在就出发 第四季", EpisodeTitle: "第3期上"},
		{EpisodeID: 3, AnimeTitle: "现在就出发 第四季", EpisodeTitle: "第7期下"},
		{EpisodeID: 4, AnimeTitle: "现在就出发 第四季", EpisodeTitle: "第7期上"},
		{EpisodeID: 5, AnimeTitle: "现在就出发 第四季", EpisodeTitle: "第7期上"},
	}
	best, details, outcome := evaluateMatchCandidates(id, candidates)
	if best.EpisodeID != 0 || outcome != "ambiguous" {
		t.Fatalf("best=%+v outcome=%s", best, outcome)
	}
	want := []string{"season_mismatch", "episode_mismatch", "part_mismatch", "ambiguous", "ambiguous"}
	for i, reason := range want {
		if details[i].Reason != reason {
			t.Errorf("candidate %d reason=%q want=%q", i+1, details[i].Reason, reason)
		}
	}
	if details[0].Season != 1 || details[0].Episode != 7 || details[0].Part != "上" {
		t.Fatalf("unexpected parsed identity: %+v", details[0])
	}
}
