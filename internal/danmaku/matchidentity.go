package danmaku

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"mooncast/internal/scraper"
)

var (
	cnSeasonRe = regexp.MustCompile(`第\s*([0-9一二两三四五六七八九十百]+)\s*季`)
	enSeasonRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(?:eason[ ._-]*)?0*([0-9]{1,3})(?:e[0-9]|[^0-9a-z]|$)`)
	cnEpisodeRe = regexp.MustCompile(`第\s*([0-9一二两三四五六七八九十百]+)\s*([集话話回期])`)
	enEpisodeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9]|s[0-9]{1,3})e(?:p(?:isode)?[ ._-]*)?0*([0-9]{1,4})(?:[^0-9a-z]|$)`)
	partRe = regexp.MustCompile(`(?:第\s*[0-9一二两三四五六七八九十百]+\s*[期集话話回])[\s.·_—\-（(【\[]*([上中下])(?:半[期集场部]|[期集场部篇])?`)
	dateRe = regexp.MustCompile(`(20[0-9]{2})[./_-]([0-9]{1,2})[./_-]([0-9]{1,2})(?:[^0-9]|$)`)
	yearRe = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)[0-9]{2})(?:[^0-9]|$)`)
	sequelTitleRe = regexp.MustCompile(`[\p{Han}A-Za-z][ \t]*[0-9]{1,2}$`)
	sourceTailRe = regexp.MustCompile(`(?i)\s+from\s+.*$`)
	sourceTagRe = regexp.MustCompile(`(?i)[【\[]\s*(?:综艺|电视剧|电影|动画|动漫|qq|腾讯|腾讯视频|爱奇艺|优酷|芒果|bilibili|哔哩哔哩|youku|iqiyi|mgtv|tencent)\s*[】\]]`)
	yearTagRe = regexp.MustCompile(`[（(]\s*(?:19|20)[0-9]{2}\s*[）)]`)
)

func mediaNumber(s string) int {
	if n, err := strconv.Atoi(s); err == nil { return n }
	digits := map[rune]int{'一':1,'二':2,'两':2,'三':3,'四':4,'五':5,'六':6,'七':7,'八':8,'九':9}
	n, pending := 0, 0
	for _, r := range s {
		switch r {
		case '十','百':
			if pending == 0 { pending = 1 }
			unit := 10
			if r == '百' { unit = 100 }
			n += pending * unit
			pending = 0
		default:
			d, ok := digits[r]
			if !ok { return 0 }
			pending = d
		}
	}
	return n + pending
}

func explicitSeason(s string) int {
	for _, re := range []*regexp.Regexp{cnSeasonRe,enSeasonRe} {
		if m := re.FindStringSubmatch(s); len(m)>1 { return mediaNumber(m[1]) }
	}
	return 0
}

func explicitEpisode(s string) int {
	for _, re := range []*regexp.Regexp{cnEpisodeRe,enEpisodeRe} {
		if m := re.FindStringSubmatch(s); len(m)>1 { return mediaNumber(m[1]) }
	}
	return 0
}

func seasonLabel(n int) string {
	digits := []rune("零一二三四五六七八九")
	if n>0 && n<10 { return "第"+string(digits[n])+"季" }
	if n>=10 && n<100 {
		s := "十"
		if n/10>1 { s=string(digits[n/10])+s }
		if n%10>0 { s+=string(digits[n%10]) }
		return "第"+s+"季"
	}
	return fmt.Sprintf("第%d季",n)
}

func partOf(s string) string {
	if m:=partRe.FindStringSubmatch(s); len(m)>1 { return m[1] }
	return ""
}

func specialOf(s string) string {
	// Descriptive text after a colon is not an edition label.
	s = strings.SplitN(strings.SplitN(s,"：",2)[0],":",2)[0]
	for _, label := range []string{"特别篇","先导片","加更","番外","花絮","预告","幕后","纯享"} {
		if strings.Contains(s,label) { return label }
	}
	return ""
}

func dateOf(s string) string {
	m:=dateRe.FindStringSubmatch(s)
	if len(m)<4 { return "" }
	y,_:=strconv.Atoi(m[1]); mo,_:=strconv.Atoi(m[2]); d,_:=strconv.Atoi(m[3])
	if mo<1||mo>12||d<1||d>31 { return "" }
	return fmt.Sprintf("%04d%02d%02d",y,mo,d)
}

func yearOf(s string) int {
	if m:=yearRe.FindStringSubmatch(s); len(m)>1 { n,_:=strconv.Atoi(m[1]); return n }
	return 0
}

type matchIdentity struct {
	name string
	season, episode, year int
	variety bool
	part, special, date string
}

func makeMatchIdentity(title,file string) matchIdentity {
	s,e:=episodeFromNames(file,title)
	id:=matchIdentity{name:searchTitleFrom(title,file),season:s,episode:e,year:yearOf(title),part:partOf(file),special:specialOf(file),date:dateOf(file)}
	if id.part=="" { id.part=partOf(title) }
	if id.special=="" { id.special=specialOf(title) }
	for _, v:=range []string{file,title} {
		if m:=cnEpisodeRe.FindStringSubmatch(v);len(m)>2&&m[2]=="期" {id.variety=true}
	}
	return id
}

func (id matchIdentity) queryName() string {
	s:=id.name
	if id.season>0 { s+=" "+seasonLabel(id.season) }
	if id.episode>0 {
		unit:="集"
		if id.variety {unit="期"}
		s+=fmt.Sprintf(" 第%d%s%s",id.episode,unit,id.part)
	}
	if id.special!=""&&!strings.Contains(s,id.special) {s+=" "+id.special}
	return strings.TrimSpace(s)
}

func compactIdentity(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r)||unicode.IsNumber(r) {return unicode.ToLower(r)}
		return -1
	},s)
}

// Remove only recognized provider metadata and season/episode markers before
// comparing titles. Numeric movie sequel suffixes remain significant.
func identityTitle(s string) string {
	// Provider metadata can be adjacent: "(2026)【综艺】from tencent".
	// Replace tags with a separator before stripping the source suffix.
	s=sourceTagRe.ReplaceAllString(s," ")
	s=yearTagRe.ReplaceAllString(s," ")
	s=sourceTailRe.ReplaceAllString(s,"")
	s=cnSeasonRe.ReplaceAllString(s," ")
	s=enSeasonRe.ReplaceAllString(s," ")
	s=cnEpisodeRe.ReplaceAllString(s," ")
	s=strings.TrimSpace(s)
	if sequelTitleRe.MatchString(s) {return compactIdentity(s)}
	t,_:=scraper.ExtractTitleAndYear(s,nil)
	return compactIdentity(t)
}

// Reject contradictory or missing explicit episode identity. Keep the reason
// alongside the score so rejected upstream candidates can be diagnosed without
// weakening the matching rules.
func scoreMatchDetailed(id matchIdentity, hit matchHit) (int, string) {
	if hit.EpisodeID <= 0 {
		return 0, "invalid_episode_id"
	}
	want, got := identityTitle(id.name), identityTitle(hit.AnimeTitle)
	if want == "" || got == "" || want != got {
		return 0, "title_mismatch"
	}
	score := 100
	season := explicitSeason(hit.AnimeTitle)
	episodeSeason := explicitSeason(hit.EpisodeTitle)
	if season > 0 && episodeSeason > 0 && season != episodeSeason {
		return 0, "season_conflict"
	}
	if season == 0 {
		season = episodeSeason
	}
	if id.season > 0 {
		if season != id.season {
			return 0, "season_mismatch"
		}
		score += 30
	}
	episode := explicitEpisode(hit.EpisodeTitle)
	if episode == 0 {
		episode = episodeOnlyNumber(hit.EpisodeTitle)
	}
	if episode == 0 && id.episode > 0 {
		// Upstream also uses "EP 12", "[12]" and bare episode numbers.
		// Only the episode title is parsed, never the anime title or ID.
		_, episode = scraper.ParseEpisodeNumbers(hit.EpisodeTitle)
	}
	if id.episode > 0 {
		if episode != id.episode {
			return 0, "episode_mismatch"
		}
		score += 30
	}
	part := partOf(hit.EpisodeTitle)
	if id.part != part && (id.episode > 0 || id.part != "") {
		return 0, "part_mismatch"
	}
	if id.part != "" {
		score += 15
	}
	edition := specialOf(hit.EpisodeTitle)
	if edition == "" {
		edition = specialOf(hit.AnimeTitle)
	}
	if id.special != edition {
		return 0, "edition_mismatch"
	}
	if id.special != "" {
		score += 15
	}
	if id.year > 0 {
		if year := yearOf(hit.AnimeTitle); year > 0 {
			if year == id.year {
				score += 10
			} else {
				score -= 10
			}
		}
	}
	if id.date != "" {
		if date := dateOf(hit.EpisodeTitle); date != "" {
			if date == id.date {
				score += 10
			} else {
				return 0, "date_mismatch"
			}
		}
	}
	return score, ""
}

func scoreMatch(id matchIdentity, hit matchHit) (int, bool) {
	score, reason := scoreMatchDetailed(id, hit)
	return score, reason == ""
}

type matchCandidateEvaluation struct {
	Hit             matchHit
	Score           int
	Reason          string
	Season          int
	Episode         int
	Part            string
	Edition         string
}

func evaluateMatchCandidates(id matchIdentity, candidates []matchHit) (matchHit, []matchCandidateEvaluation, string) {
	evaluations := make([]matchCandidateEvaluation, 0, len(candidates))
	bestScore := -1
	for _, candidate := range candidates {
		score, reason := scoreMatchDetailed(id, candidate)
		season := explicitSeason(candidate.AnimeTitle)
		if season == 0 {
			season = explicitSeason(candidate.EpisodeTitle)
		}
		episode := explicitEpisode(candidate.EpisodeTitle)
		if episode == 0 {
			episode = episodeOnlyNumber(candidate.EpisodeTitle)
		}
		if episode == 0 && id.episode > 0 {
			_, episode = scraper.ParseEpisodeNumbers(candidate.EpisodeTitle)
		}
		edition := specialOf(candidate.EpisodeTitle)
		if edition == "" {
			edition = specialOf(candidate.AnimeTitle)
		}
		evaluations = append(evaluations, matchCandidateEvaluation{
			Hit: candidate, Score: score, Reason: reason,
			Season: season, Episode: episode, Part: partOf(candidate.EpisodeTitle), Edition: edition,
		})
		if reason == "" && score > bestScore {
			bestScore = score
		}
	}
	if len(evaluations) == 0 {
		return matchHit{}, evaluations, "no_candidates"
	}
	if bestScore < 0 {
		return matchHit{}, evaluations, "all_rejected"
	}

	// Match the original chooseMatch behavior: equal top scores are ambiguous
	// only when they refer to different episode IDs.
	var best matchHit
	topIDs := make(map[int64]struct{})
	for _, evaluation := range evaluations {
		if evaluation.Reason == "" && evaluation.Score == bestScore {
			topIDs[evaluation.Hit.EpisodeID] = struct{}{}
			best = evaluation.Hit
		}
	}
	if len(topIDs) > 1 {
		for i := range evaluations {
			if evaluations[i].Reason == "" && evaluations[i].Score == bestScore {
				evaluations[i].Reason = "ambiguous"
			} else if evaluations[i].Reason == "" {
				evaluations[i].Reason = "lower_score"
			}
		}
		return matchHit{}, evaluations, "ambiguous"
	}
	for i := range evaluations {
		if evaluations[i].Reason == "" && evaluations[i].Score == bestScore {
			evaluations[i].Reason = "selected"
		} else if evaluations[i].Reason == "" {
			evaluations[i].Reason = "lower_score"
		}
	}
	return best, evaluations, "matched"
}

// Equal-scoring distinct episode IDs are ambiguous; do not guess from order.
func chooseMatch(id matchIdentity, candidates []matchHit) matchHit {
	best, _, _ := evaluateMatchCandidates(id, candidates)
	return best
}
