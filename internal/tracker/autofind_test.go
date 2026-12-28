package tracker

import "testing"

func TestCandidateAcceptableRules(t *testing.T) {
	existing := newEpisodeState()
	existing.videos = 2
	existing.addEpisode(1, 1)
	existing.addEpisode(1, 2)

	subset := newEpisodeState()
	subset.videos = 1
	subset.addEpisode(1, 1)
	if candidateAcceptable(autoFindModeDead, subset, existing, subset.missingCount(existing)) {
		t.Fatalf("dead-heal must reject a subset source that only covers E01")
	}

	same := newEpisodeState()
	same.videos = 2
	same.addEpisode(1, 1)
	same.addEpisode(1, 2)
	if !candidateAcceptable(autoFindModeDead, same, existing, same.missingCount(existing)) {
		t.Fatalf("dead-heal should accept a full replacement covering E01-E02")
	}
	if candidateAcceptable(autoFindModeProactive, same, existing, same.missingCount(existing)) {
		t.Fatalf("proactive auto-find must not switch when there is no missing episode")
	}

	newer := newEpisodeState()
	newer.videos = 4
	for i := 1; i <= 4; i++ {
		newer.addEpisode(1, i)
	}
	if !candidateAcceptable(autoFindModeDead, newer, existing, newer.missingCount(existing)) {
		t.Fatalf("dead-heal should accept newer source")
	}
	if !candidateAcceptable(autoFindModeProactive, newer, existing, newer.missingCount(existing)) {
		t.Fatalf("proactive auto-find should accept source with new episodes")
	}

	wrongSeason := newEpisodeState()
	wrongSeason.videos = 2
	wrongSeason.addEpisode(2, 1)
	wrongSeason.addEpisode(2, 2)
	if candidateAcceptable(autoFindModeDead, wrongSeason, existing, wrongSeason.missingCount(existing)) {
		t.Fatalf("auto-find must reject a candidate from another season")
	}
}

func TestTitleMatchHelpers(t *testing.T) {
	keys := expectedNameKeys("凡人修仙传", "测试剧集 第二季")
	if !titleMatchesAny("凡人修仙传 4K 60帧 更新至120集", keys) {
		t.Fatalf("expected exact show name in search title to match")
	}
	if !titleMatchesAny("凡人修仙传第二季 4K", keys) {
		t.Fatalf("expected base show name match")
	}
	if titleMatchesAny("完全无关的综艺 2026", keys) {
		t.Fatalf("unrelated title should not match")
	}
	if got := cleanSearchQuery("测试剧集 第二季 (2026) 4K 更新至10集"); got != "测试剧集" {
		t.Fatalf("unexpected cleaned query: %q", got)
	}
}
