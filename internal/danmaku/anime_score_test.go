package danmaku

import "testing"

func TestAnimeAffinityScoringItem(t *testing.T) {
	anime := AnimeCandidate{Provider: "animeko", Title: "测试作品", MediaType: "anime", Year: 2026, EpisodeCount: 12}
	tv := AnimeCandidate{Provider: "tencent", Title: "测试作品", MediaType: "tv", Year: 2026, EpisodeCount: 12}

	// 明确动漫：动漫候选拿满动漫匹配项，真人剧候选掉出候补线。
	explicit := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "anime", Episode: 1, DurationSec: 1440, Year: 2026})
	if queryAnimeAffinity(explicit) != animeAffinityExplicit {
		t.Fatalf("explicit affinity = %d", queryAnimeAffinity(explicit))
	}
	if score, reject := candidateConfidence(explicit, anime); reject != "" || score < 90 {
		t.Fatalf("explicit anime candidate: score=%d reject=%s", score, reject)
	}
	if score, reject := candidateConfidence(explicit, tv); reject == "" && score >= 70 {
		t.Fatalf("live-action candidate should be filtered for explicit anime: score=%d reject=%s", score, reject)
	}

	// tv + 单集 24 分钟：动漫候选优先，真人剧候选保留但分数更低。
	likely := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "tv", Episode: 1, DurationSec: 1440, Year: 2026})
	if queryAnimeAffinity(likely) != animeAffinityLikely {
		t.Fatalf("likely affinity = %d", queryAnimeAffinity(likely))
	}
	animeScore, animeReject := candidateConfidence(likely, anime)
	tvScore, tvReject := candidateConfidence(likely, tv)
	if animeReject != "" || tvReject != "" || animeScore < 85 || tvScore < 70 || animeScore <= tvScore {
		t.Fatalf("likely: anime=(%d,%s) tv=(%d,%s)", animeScore, animeReject, tvScore, tvReject)
	}

	// 片长未知：动漫倾向为「可能」，双方都保留，tv 凭媒体类型匹配略占优。
	maybe := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "tv", Episode: 1, Year: 2026})
	if queryAnimeAffinity(maybe) != animeAffinityMaybe {
		t.Fatalf("maybe affinity = %d", queryAnimeAffinity(maybe))
	}
	mAnimeScore, mAnimeReject := candidateConfidence(maybe, anime)
	mTVScore, mTVReject := candidateConfidence(maybe, tv)
	if mAnimeReject != "" || mTVReject != "" || mAnimeScore < 80 || mTVScore < 80 || mTVScore < mAnimeScore {
		t.Fatalf("maybe: anime=(%d,%s) tv=(%d,%s)", mAnimeScore, mAnimeReject, mTVScore, mTVReject)
	}

	// 常规 45 分钟剧集：明确非动漫，动漫候选动漫项 0 分并被筛掉。
	long := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "tv", Episode: 1, DurationSec: 2700, Year: 2026})
	if queryAnimeAffinity(long) != animeAffinityNone {
		t.Fatalf("long tv affinity = %d", queryAnimeAffinity(long))
	}
	if score, reject := candidateConfidence(long, anime); reject == "" && score >= 70 {
		t.Fatalf("anime candidate should rank below threshold on long tv: score=%d", score)
	}
	if score, reject := candidateConfidence(long, tv); reject != "" || score < 90 {
		t.Fatalf("live-action candidate on long tv: score=%d reject=%s", score, reject)
	}

	// 电影：动漫候选不得分，电影候选拿满分。
	movie := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "movie", Year: 2026})
	film := AnimeCandidate{Provider: "tencent", Title: "测试作品", MediaType: "movie", Year: 2026}
	animeMovie := AnimeCandidate{Provider: "bahamut", Title: "测试作品", MediaType: "anime", Year: 2026, EpisodeCount: 1}
	if score, reject := candidateConfidence(movie, film); reject != "" || score < 95 {
		t.Fatalf("movie candidate: score=%d reject=%s", score, reject)
	}
	// 无动漫关键词的电影请求无法判断是否动漫：不计该评分项，动漫电影候选仍应过线。
	if score, reject := candidateConfidence(movie, animeMovie); reject != "" || score < 80 {
		t.Fatalf("anime movie candidate on neutral movie: score=%d reject=%s", score, reject)
	}

	// 带「剧场版/动画」等信号的动画电影：动漫候选明显优先，普通电影候选仍保留在候补线以上。
	animeFilm := ParseMatchQuery(MatchRequest{Title: "测试作品 剧场版", MediaType: "movie", Year: 2026})
	if queryAnimeAffinity(animeFilm) != animeAffinityExplicit {
		t.Fatalf("anime movie affinity = %d", queryAnimeAffinity(animeFilm))
	}
	animeCand := AnimeCandidate{Provider: "animeko", Title: "测试作品 剧场版", MediaType: "anime", Year: 2026, EpisodeCount: 1}
	filmCand := AnimeCandidate{Provider: "tencent", Title: "测试作品 剧场版", MediaType: "movie", Year: 2026}
	animeFilmScore, animeFilmReject := candidateConfidence(animeFilm, animeCand)
	filmScore, filmReject := candidateConfidence(animeFilm, filmCand)
	if animeFilmReject != "" || filmReject != "" || animeFilmScore < 85 || filmScore < 70 || animeFilmScore <= filmScore {
		t.Fatalf("anime movie: anime=(%d,%s) film=(%d,%s)", animeFilmScore, animeFilmReject, filmScore, filmReject)
	}

	// 综艺：动漫候选被硬门禁拒绝。
	variety := ParseMatchQuery(MatchRequest{Title: "测试作品", MediaType: "variety", Episode: 1, Year: 2026})
	if _, reject := candidateConfidence(variety, anime); reject == "" {
		t.Fatal("variety must reject anime candidate")
	}

	// 弹幕源本身是动漫专属源时也应识别为动漫候选。
	if !isAnimeCandidate(AnimeCandidate{Provider: "bahamut"}) || !isAnimeCandidate(AnimeCandidate{Provider: "animeko"}) {
		t.Fatal("anime provider not recognized")
	}
	if isAnimeCandidate(tv) {
		t.Fatal("live-action tv candidate misidentified as anime")
	}
}
