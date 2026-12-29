package danmaku

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	datePattern         = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:[年./_-]([0-9]{1,2})[月./_-]([0-9]{1,2})|([0-9]{2})([0-9]{2}))(?:日|[^0-9]|$)`)
	issuePattern        = regexp.MustCompile(`(?:第\s*)?([0-9一二三四五六七八九十百]+)\s*期`)
	issueSegmentPattern = regexp.MustCompile(`^\s*[（(【\[·:：._-]?\s*([上中下]|[一二三四五六七八九十])(?:集|篇|半场|半期|部分|部)?\s*(?:[）)】\]·:： ._-]|$)`)
	segmentPattern      = regexp.MustCompile(`[（(【\[]\s*([上中下]|[一二三四五六七八九十])(?:集|篇|半场|半期|部分|部)?\s*[）)】\]]|(?:^|[ ._·:：-])([上中下])(?:集|篇|半场|半期|$|[ ._·:：-])`)
	specialPattern      = regexp.MustCompile(`(?i)(?:^|[ ._\[(（-])(OVA|OAD|SP)\s*0*(\d*)(?:$|[ ._\])）-])`)
	partPattern         = regexp.MustCompile(`(?i)\bpart[ ._-]*([0-9]{1,2})\b`)
	absolutePattern     = regexp.MustCompile(`(?i)(?:总第|總第|absolute[ ._-]*|abs[ ._-]*)(\d{1,4})(?:集|话|話|\b)`)
	reYearOnly          = regexp.MustCompile(`^[0-9]{4}$`)
)

type episodeEdition struct {
	Date, Issue   int
	Segment, Kind string
}

// editionTags 标识非正片/衍生栏目，避免花絮、回顾、陪看等条目与正片同号打平或抢跑。
// 顺序决定归类标签，必须先匹配更具体的词。
var editionTags = []struct{ tag, kind string }{
	{"加更", "加更"},
	{"纯享", "纯享"},
	{"会员版", "会员版"},
	{"先导", "先导"},
	{"番外", "番外"},
	{"特别篇", "特别篇"},
	{"特别策划", "特别策划"},
	{"花絮", "花絮"},
	{"预告", "预告"},
	{"精编回顾", "回顾"},
	{"回顾特辑", "回顾"},
	{"往期回顾", "回顾"},
	{"精彩回顾", "回顾"},
	{"精编", "精编"},
	{"特辑", "特辑"},
	{"福利篇", "福利"},
	{"福利版", "福利"},
	{"抢鲜", "抢鲜"},
	{"抢先", "抢鲜"},
	{"陪看", "陪看"},
	{"直拍", "直拍"},
	{"未播", "未播"},
	{"彩蛋", "彩蛋"},
	{"母带", "母带"},
	{"豫见", "豫见"},
	{"离场之后", "离场之后"},
	{"赛前集结", "赛前集结"},
	{"超前企划", "超前企划"},
	{"高光时刻", "高光"},
	{"预热直播", "预热直播"},
	{"旅行日记", "日记"},
	{"脱友日记", "日记"},
	{"top10", "精选"},
	{"好好玩公园", "好好玩"},
	{"冠军团段子", "精选"},
}

// Delimited dates require both separators; compact dates require exactly eight digits.
// The span excludes the following boundary character, except the literal 日 suffix.
func editionDateSpan(s string) (value, start, end int) {
	m := datePattern.FindStringSubmatchIndex(s)
	if m == nil {
		return 0, -1, -1
	}
	y, _ := strconv.Atoi(s[m[2]:m[3]])
	mi, di := 4, 6
	if m[mi] < 0 {
		mi, di = 8, 10
	}
	mo, _ := strconv.Atoi(s[m[mi]:m[mi+1]])
	d, _ := strconv.Atoi(s[m[di]:m[di+1]])
	date := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if int(date.Month()) != mo || date.Day() != d {
		return 0, -1, -1
	}
	end = m[di+1]
	if strings.HasPrefix(s[end:], "日") {
		end += len("日")
	}
	return y*10000 + mo*100 + d, m[2], end
}

func parseEditionDate(s string) int {
	date, _, _ := editionDateSpan(s)
	return date
}

// A date followed by 期 is a date label, not an issue number.
func editionIssueIndex(s string, dateStart, dateEnd int) []int {
	for _, loc := range issuePattern.FindAllStringSubmatchIndex(s, -1) {
		if dateStart >= 0 && loc[2] < dateEnd && loc[3] > dateStart {
			continue
		}
		return loc
	}
	return nil
}

func parseEdition(s string) (e episodeEdition) {
	var dateStart, dateEnd int
	e.Date, dateStart, dateEnd = editionDateSpan(s)
	if loc := editionIssueIndex(s, dateStart, dateEnd); loc != nil {
		e.Issue = cnToInt(s[loc[2]:loc[3]])
		if m := issueSegmentPattern.FindStringSubmatch(s[loc[1]:]); m != nil {
			e.Segment = m[1]
		}
	}
	if dateEnd >= 0 && e.Segment == "" {
		suffix := strings.TrimSpace(s[dateEnd:])
		suffix = strings.TrimPrefix(suffix, "期")
		if m := issueSegmentPattern.FindStringSubmatch(suffix); m != nil {
			e.Segment = m[1]
		}
	}
	if m := segmentPattern.FindStringSubmatch(s); m != nil && e.Segment == "" {
		e.Segment = m[1] + m[2]
	}
	low := strings.ToLower(s)
	for _, def := range editionTags {
		if strings.Contains(low, def.tag) {
			e.Kind = def.kind
			break
		}
	}
	if m := specialPattern.FindStringSubmatch(s); m != nil {
		e.Kind = strings.ToUpper(m[1])
	}
	return
}

// requestEdition 合并播放文件名与作品标题的版本提示。
// 文件名是真实播放内容，其版本标签（加更/花絮/特别篇等）具有强制约束力；
// 作品标题里出现的「特别篇」等字样可能只是剧集条目名，仅在缺少文件名时才作为软性偏好保留，
// 否则会像「哈哈哈哈哈 特别篇」一样把所有正片分集都判成 edition_mismatch。
func requestEdition(fileName, title string) (episodeEdition, bool) {
	te := parseEdition(title)
	if strings.TrimSpace(fileName) == "" {
		return te, te.Kind != ""
	}
	fe := parseEdition(fileName)
	e := fe
	if e.Date == 0 {
		e.Date = te.Date
	}
	if e.Issue == 0 {
		e.Issue = te.Issue
	}
	if e.Segment == "" {
		e.Segment = te.Segment
	}
	return e, false
}

func addEpisodeHints(pq *ParsedQuery, req MatchRequest) {
	pq.original = strings.TrimSpace(req.OriginalTitle)
	pq.manualEpisode = req.EpisodeOverride > 0 || req.BindEpisodeOffset != 0
	raw := req.FileName + " " + req.Title
	e, softKind := requestEdition(req.FileName, req.Title)
	pq.softKind = softKind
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
		_, start, end := editionDateSpan(req.Title)
		if loc := editionIssueIndex(req.Title, start, end); loc != nil && loc[0] > 0 {
			if title := cleanMediaTitle(req.Title[:loc[0]]); title != "" {
				pq.CleanTitle, pq.SearchQuery, pq.NormCore = title, title, normalizeTitleCore(title)
			}
		}
	}
	pq.edition = e
	pq.IsSpecial = pq.IsSpecial || e.Kind != ""
}

// Merge structured hints from both platform titles, rejecting contradictory metadata.
func candidateEdition(ep EpisodeCandidate) (episodeEdition, bool) {
	a, b := parseEdition(ep.Title), parseEdition(ep.alternateTitle)
	if (a.Date != 0 && b.Date != 0 && a.Date != b.Date) ||
		(a.Issue != 0 && b.Issue != 0 && a.Issue != b.Issue) ||
		(a.Segment != "" && b.Segment != "" && a.Segment != b.Segment) ||
		(a.Kind != "" && b.Kind != "" && a.Kind != b.Kind) {
		return a, false
	}
	if a.Date == 0 {
		a.Date = b.Date
	}
	if a.Issue == 0 {
		a.Issue = b.Issue
	}
	if a.Segment == "" {
		a.Segment = b.Segment
	}
	if a.Kind == "" {
		a.Kind = b.Kind
	}
	return a, true
}

// embeddedIssuePrefix 返回「第N期」之前的前缀（剔除日期与季号标记）。
// 平台偶尔把衍生栏目命名为「今天宇宙闪烁了吗第2期」这类长前缀形式；
// 正片的前缀通常为空或就是作品名，据此区分避免裸请求错配到衍生节目。
func embeddedIssuePrefix(s string) string {
	if _, _, dateEnd := editionDateSpan(s); dateEnd > 0 {
		s = strings.TrimPrefix(strings.TrimSpace(s[dateEnd:]), "期")
	}
	loc := issuePattern.FindStringIndex(s)
	if loc == nil || loc[0] == 0 {
		return ""
	}
	prefix := s[:loc[0]]
	prefix = reSeasonCN.ReplaceAllString(prefix, "")
	prefix = reSeasonEN.ReplaceAllString(prefix, "")
	return strings.Trim(prefix, " ._·:：-—()（）[]【】")
}

func prefixMatchesShow(prefix string, pq ParsedQuery) bool {
	p := normalizeTitleCore(prefix)
	if p == "" || reYearOnly.MatchString(p) {
		return true
	}
	want := pq.NormCore
	if want == "" {
		return true
	}
	return p == want || strings.Contains(want, p) || strings.Contains(p, want)
}

// editionScore is shared by selection and diagnostics so rejection reasons cannot drift.
func editionScore(ep EpisodeCandidate, pq ParsedQuery) (int, string) {
	want := pq.edition
	got, consistent := candidateEdition(ep)
	if !consistent {
		return 0, "metadata_conflict"
	}
	if got.Kind != want.Kind {
		if !(pq.softKind && want.Kind != "" && got.Kind == "") {
			return 0, "edition_mismatch"
		}
	}
	if got.Segment != want.Segment {
		if got.Segment == "" {
			return 0, "segment_missing"
		}
		return 0, "segment_mismatch"
	}
	if want.Kind == "" {
		if containsJunkKeyword(ep.Title) || containsJunkKeyword(ep.alternateTitle) {
			return 0, "junk_title"
		}
		if prefix := embeddedIssuePrefix(ep.Title); prefix != "" && !prefixMatchesShow(prefix, pq) {
			return 0, "embedded_issue_prefix"
		}
	}
	score := 0
	if pq.softKind && want.Kind != "" && got.Kind == want.Kind {
		score += 2
	}
	if want.Date != 0 && got.Date != 0 {
		if want.Date != got.Date {
			return 0, "date_mismatch"
		}
		score += 8
	}
	n := got.Issue
	if n == 0 {
		m := specialPattern.FindStringSubmatch(ep.Title)
		if m == nil {
			m = specialPattern.FindStringSubmatch(ep.alternateTitle)
		}
		if m != nil && m[2] != "" {
			n, _ = strconv.Atoi(m[2])
		} else if score == 0 {
			n = ep.EpisodeNum
		}
	}
	if pq.Episode > 0 && n > 0 {
		if n != pq.Episode {
			return 0, "issue_mismatch"
		}
		score += 4
	}
	if score == 0 && want.Kind != "" && pq.Episode == 0 {
		score = 1
	}
	if score == 0 {
		return 0, "identity_missing"
	}
	if pq.DurationSec > 0 && ep.DurationSec > 0 && math.Abs(float64(ep.DurationSec)-pq.DurationSec) < pq.DurationSec*0.05 {
		score++
	}
	return score, ""
}

// 对同一期上下段、加更版及特别篇拒绝按列表下标猜测。
// 同分时仅以片长裁决：唯一最长且明显更长的条目可视为正片，仍打平则拒配。
func pickEdition(eps []EpisodeCandidate, pq ParsedQuery) (EpisodeCandidate, bool) {
	best := 0
	var top []EpisodeCandidate
	for _, ep := range eps {
		score, reason := editionScore(ep, pq)
		if reason != "" {
			continue
		}
		if score > best {
			best, top = score, append(top[:0], ep)
		} else if score == best {
			top = append(top, ep)
		}
	}
	if best <= 0 || len(top) == 0 {
		return EpisodeCandidate{}, false
	}
	if len(top) == 1 {
		return top[0], true
	}
	maxDur, maxCount, winner := -1, 0, top[0]
	for _, ep := range top {
		switch {
		case ep.DurationSec > maxDur:
			maxDur, maxCount, winner = ep.DurationSec, 1, ep
		case ep.DurationSec == maxDur:
			maxCount++
		}
	}
	if maxCount == 1 && maxDur > 0 {
		second := 0
		for _, ep := range top {
			if ep.DurationSec != maxDur && ep.DurationSec > second {
				second = ep.DurationSec
			}
		}
		if maxDur-second >= 60 {
			return winner, true
		}
	}
	return EpisodeCandidate{}, false
}
