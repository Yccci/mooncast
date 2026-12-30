package pansou

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var cardYear = regexp.MustCompile("^(?:\\([0-9]{4}\\)|（[0-9]{4}）|\\[[0-9]{4}\\]|【[0-9]{4}】)")
var cardDetailPrefix = regexp.MustCompile("(?i)^(?:更新|更至|更[0-9]|第[0-9]|全[0-9]|共[0-9]|[0-9]+集|S[0-9]+E[0-9]+|EP[0-9]+|4K|1080P|2160P|HDR|WEB-DL|杜比|高码)")

// Only split an explicit title prefix; never replace an unrelated or ambiguous
// share title with the search keyword. Keep the full original title separately.
func splitSearchCardTitle(title, keyword string) (string, string) {
	title, keyword = strings.TrimSpace(title), strings.TrimSpace(keyword)
	if keyword == "" || len(title) < len(keyword) || !strings.EqualFold(title[:len(keyword)], keyword) {
		return title, ""
	}
	rest := title[len(keyword):]
	if rest == "" {
		return title, ""
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if !unicode.IsSpace(r) && !strings.ContainsRune("·|:：_-【[（(", r) && !cardDetailPrefix.MatchString(rest) {
		return title, ""
	}
	name := title[:len(keyword)]
	rest = strings.TrimSpace(rest)
	if year := cardYear.FindString(rest); year != "" {
		name += " " + year
		rest = rest[len(year):]
	}
	rest = strings.Trim(rest, " \t\r\n·|:：_-")
	return name, rest
}
