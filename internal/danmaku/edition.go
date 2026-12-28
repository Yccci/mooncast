package danmaku

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	datePattern = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:[年./_-]([0-9]{1,2})[月./_-]([0-9]{1,2})|([0-9]{2})([0-9]{2}))(?:日|[^0-9]|$)`)
	issuePattern = regexp.MustCompile(`(?:第\s*)?([0-9一二三四五六七八九十百]+)\s*期`)
	issueSegmentPattern = regexp.MustCompile(`^\s*[（(【\[·:：._-]?\s*([上中下])(?:集|篇|半场|半期|[）)】\]·:： ._-]|$)`)
	segmentPattern = regexp.MustCompile(`[（(【\[]\s*([上中下])(?:集|篇|半场|半期)?\s*[）)】\]]|(?:^|[ ._·:：-])([上中下])(?:集|篇|半场|半期|$|[ ._·:：-])`)
	specialPattern = regexp.MustCompile(`(?i)(?:^|[ ._\[(（-])(OVA|OAD|SP)\s*0*(\d*)(?:$|[ ._\])）-])`)
	partPattern = regexp.MustCompile(`(?i)\bpart[ ._-]*([0-9]{1,2})\b`)
	absolutePattern = regexp.MustCompile(`(?i)(?:总第|總第|absolute[ ._-]*|abs[ ._-]*)(\d{1,4})(?:集|话|話|\b)`)
)

type episodeEdition struct {
	Date, Issue int
	Segment, Kind string
}

// Delimited dates require both separators; compact dates require exactly eight digits.
func parseEditionDate(s string) int {
	if m := datePattern.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		month, day := m[2], m[3]
		if month == "" {
			month, day = m[4], m[5]
		}
		mo, _ := strconv.Atoi(month)
		d, _ := strconv.Atoi(day)
		date := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if int(date.Month()) == mo && date.Day() == d {
			return y*10000 + mo*100 + d
		}
	}
	return 0
}

func parseEdition(s string) (e episodeEdition) {
	e.Date = parseEditionDate(s)
	if loc := issuePattern.FindStringSubmatchIndex(s); loc != nil {
		e.Issue = cnToInt(s[loc[2]:loc[3]])
		if m := issueSegmentPattern.FindStringSubmatch(s[loc[1]:]); m != nil {
			e.Segment = m[1]
		}
	}
	if m := segmentPattern.FindStringSubmatch(s); m != nil && e.Segment == "" {
		e.Segment = m[1] + m[2]
	}
	for _, tag := range []string{"加更", "纯享", "会员版", "先导", "番外", "特别篇", "花絮", "预告"} {
		if strings.Contains(s, tag) {
			e.Kind = tag
			break
		}
	}
	if m := specialPattern.FindStringSubmatch(s); m != nil {
		e.Kind = strings.ToUpper(m[1])
	}
	return
}

func addEpisodeHints(pq *ParsedQuery, req MatchRequest) {
	pq.original = strings.TrimSpace(req.OriginalTitle)
	pq.manualEpisode = req.EpisodeOverride > 0 || req.BindEpisodeOffset != 0
	raw := req.FileName + " " + req.Title
	e := parseEdition(raw)
	if pq.MediaType != "movie" && (e.Issue > 0 || pq.MediaType == "variety" || (e.Date != 0 && e.Segment != "")) {
		pq.MediaType = "variety"
		if e.Issue > 0 && !pq.manualEpisode {
			pq.Episode = e.Issue
		}
	} else {
		e.Date, e.Segment = 0, ""
	}
	if m := specialPattern.FindStringSubmatch(raw); m != nil && !pq.manualEpisode && m[2] != "" {
		pq.Episode, _ = strconv.Atoi(m[2])
	}
	if m := absolutePattern.FindStringSubmatch(raw); m != nil && pq.Season > 1 && !pq.manualEpisode {
		pq.absolute, _ = strconv.Atoi(m[1])
	}
	if m := partPattern.FindStringSubmatch(raw); m != nil {
		pq.part, _ = strconv.Atoi(m[1])
	}
	if pq.MediaType == "variety" && req.Title != "" {
		if loc := issuePattern.FindStringIndex(req.Title); loc != nil && loc[0] > 0 {
			if title := cleanMediaTitle(req.Title[:loc[0]]); title != "" {
				pq.CleanTitle, pq.SearchQuery, pq.NormCore = title, title, normalizeTitleCore(title)
			}
		}
	}
	pq.edition = e
	pq.IsSpecial = pq.IsSpecial || e.Kind != ""
}

// 对同一期上下段、加更版及特别篇拒绝按列表下标猜测。
func pickEdition(eps []EpisodeCandidate, pq ParsedQuery) (EpisodeCandidate, bool) {
	want := pq.edition
	best, tie := 0, false
	var winner EpisodeCandidate
	for _, ep := range eps {
		got := parseEdition(ep.Title)
		if got.Kind != want.Kind || got.Segment != want.Segment || (want.Kind == "" && containsJunkKeyword(ep.Title)) {
			continue
		}
		score := 0
		if want.Date != 0 && got.Date != 0 {
			if want.Date != got.Date {
				continue
			}
			score += 8
		}
		n := got.Issue
		if n == 0 {
			if m := specialPattern.FindStringSubmatch(ep.Title); m != nil && m[2] != "" {
				n, _ = strconv.Atoi(m[2])
			} else if score == 0 {
				n = ep.EpisodeNum
			}
		}
		if pq.Episode > 0 && n > 0 {
			if n != pq.Episode {
				continue
			}
			score += 4
		}
		if score == 0 && want.Kind != "" && pq.Episode == 0 {
			score = 1
		}
		if score == 0 {
			continue
		}
		if pq.DurationSec > 0 && ep.DurationSec > 0 && math.Abs(float64(ep.DurationSec)-pq.DurationSec) < pq.DurationSec*0.05 {
			score++
		}
		if score > best {
			best, winner, tie = score, ep, false
		} else if score == best {
			tie = true
		}
	}
	return winner, best > 0 && !tie
}
