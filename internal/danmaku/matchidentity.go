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

// Reject contradictory or missing explicit episode identity. A year mismatch
// is a ranking penalty because release and broadcast years can differ.
func scoreMatch(id matchIdentity, hit matchHit) (int,bool) {
	if hit.EpisodeID<=0 {return 0,false}
	want,got:=identityTitle(id.name),identityTitle(hit.AnimeTitle)
	if want==""||got==""||want!=got {return 0,false}
	score:=100
	s:=explicitSeason(hit.AnimeTitle)
	es:=explicitSeason(hit.EpisodeTitle)
	if s>0&&es>0&&s!=es {return 0,false}
	if s==0 {s=es}
	if id.season>0 {
		if s!=id.season {return 0,false}
		score+=30
	}
	e:=explicitEpisode(hit.EpisodeTitle)
	if e==0 {e=episodeOnlyNumber(hit.EpisodeTitle)}
	if e==0 && id.episode>0 {
		// Upstream also uses "EP 12", "[12]" and bare episode numbers.
		// Only the episode title is parsed, never the anime title or ID.
		_, e = scraper.ParseEpisodeNumbers(hit.EpisodeTitle)
	}
	if id.episode>0 {
		if e!=id.episode {return 0,false}
		score+=30
	}
	p:=partOf(hit.EpisodeTitle)
	if id.part!=p && (id.episode>0||id.part!="") {return 0,false}
	if id.part!="" {score+=15}
	edition:=specialOf(hit.EpisodeTitle)
	if edition=="" {edition=specialOf(hit.AnimeTitle)}
	if id.special!=edition {return 0,false}
	if id.special!="" {score+=15}
	if id.year>0 {
		if y:=yearOf(hit.AnimeTitle);y>0 {
			if y==id.year {score+=10} else {score-=10}
		}
	}
	if id.date!="" {
		if d:=dateOf(hit.EpisodeTitle);d!="" {
			if d==id.date {score+=10} else {return 0,false}
		}
	}
	return score,true
}

// Equal-scoring distinct episode IDs are ambiguous; do not guess from order.
func chooseMatch(id matchIdentity, candidates []matchHit) matchHit {
	var best matchHit
	bestScore:=-1
	ambiguous:=false
	for _, candidate:=range candidates {
		score,ok:=scoreMatch(id,candidate)
		if !ok {continue}
		if score>bestScore {best,bestScore,ambiguous=candidate,score,false
		} else if score==bestScore&&candidate.EpisodeID!=best.EpisodeID {ambiguous=true}
	}
	if ambiguous {return matchHit{}}
	return best
}
