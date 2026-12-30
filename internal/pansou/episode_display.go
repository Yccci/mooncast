package pansou

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	displayUpdate = regexp.MustCompile("(?:更新至|更至|更新到|更新|更)\\s*(?:第)?\\s*0*(\\d{1,4})\\s*(?:([集话期話])|$|[\\s\\]】)）|/|,，])")
	displayChineseRange = regexp.MustCompile("(?:^|[^0-9])(?:第)?\\s*0*(\\d{1,4})\\s*[-~～至到]\\s*(?:第)?\\s*0*(\\d{1,4})\\s*([集话期話])")
	displayEnglishRange = regexp.MustCompile("(?i)(?:^|[^0-9A-Za-z]|S[0-9]{1,2})(?:EP|E)\\s*0*(\\d{1,4})\\s*[-~～至到]\\s*(?:EP|E)?\\s*0*(\\d{1,4})(?:$|[^0-9A-Za-z])")
	displayFull = regexp.MustCompile("(?:全\\s*0*(\\d{1,4})\\s*([集话期話])|(?:^|[^0-9])0*(\\d{1,4})\\s*([集话期話])\\s*(?:完结|全(?:$|[^\\p{Han}])|合集))")
	displayTotal = regexp.MustCompile("共\\s*0*(\\d{1,4})\\s*([集话期話])")
	displayChineseSingle = regexp.MustCompile("第\\s*0*(\\d{1,4})\\s*([集话期話])")
	displayEnglishSingle = regexp.MustCompile("(?i)(?:^|[^0-9A-Za-z]|S[0-9]{1,2})(?:EP|E)\\s*0*(\\d{1,4})(?:$|[^0-9A-Za-z])")
)

// shareEpisodeLabel describes only what the share title claims.
// It does not change the original episode count, verification or ranking.
func shareEpisodeLabel(title string) string {
	title = strings.TrimSpace(title)
	number := func(raw string) int {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > maxValidEpisodeCount || isLikelyMMDDDate(n, title) {
			return 0
		}
		return n
	}
	unit := func(raw string) string {
		switch raw {
		case "期":
			return "期"
		case "话", "話":
			return "话"
		default:
			return "集"
		}
	}
	// Explicit progress wins over advertised total or completion.
	if m := displayUpdate.FindStringSubmatch(title); m != nil {
		if n := number(m[1]); n > 0 {
			return fmt.Sprintf("更至%d%s", n, unit(m[2]))
		}
	}
	// A named range is more specific than a total. A complete 1-N
	// range may be labeled full only when the title also says it is complete.
	for _, re := range []*regexp.Regexp{displayChineseRange, displayEnglishRange} {
		if m := re.FindStringSubmatch(title); m != nil {
			a, b := number(m[1]), number(m[2])
			if a > 0 && b >= a {
				u := "集"
				if len(m) > 3 {
					u = unit(m[3])
				}
				if a == b {
					return fmt.Sprintf("第%d%s", a, u)
				}
				if a == 1 && strings.Contains(title, "完结") {
					return fmt.Sprintf("全%d%s", b, u)
				}
				return fmt.Sprintf("%d-%d%s", a, b, u)
			}
		}
	}
	// A single specific episode is not a complete series, even if the
	// title additionally advertises the series' total number of episodes.
	for _, re := range []*regexp.Regexp{displayChineseSingle, displayEnglishSingle} {
		if m := re.FindStringSubmatch(title); m != nil {
			if n := number(m[1]); n > 0 {
				u := "集"
				if len(m) > 2 {
					u = unit(m[2])
				}
				return fmt.Sprintf("第%d%s", n, u)
			}
		}
	}
	if m := displayFull.FindStringSubmatch(title); m != nil {
		raw, u := m[1], m[2]
		if raw == "" {
			raw, u = m[3], m[4]
		}
		if n := number(raw); n > 0 {
			return fmt.Sprintf("全%d%s", n, unit(u))
		}
	}
	if m := displayTotal.FindStringSubmatch(title); m != nil {
		if n := number(m[1]); n > 0 {
			return fmt.Sprintf("共%d%s", n, unit(m[2]))
		}
	}
	return ""
}
