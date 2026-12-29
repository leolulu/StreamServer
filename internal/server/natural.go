package server

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Only convert numbered series markers, leaving titles and actual paths intact.
var episodeNumber = regexp.MustCompile(`第[零〇一二两三四五六七八九十百千]+[季集话部章]`)
var numeral = map[rune]int{
	'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5,
	'六': 6, '七': 7, '八': 8, '九': 9, '十': 10, '百': 100, '千': 1000,
}

func episodeKey(marker string) string {
	r := []rune(marker)
	if !strings.ContainsAny(string(r[1:len(r)-1]), "十百千") {
		var key strings.Builder
		key.WriteRune('第')
		for _, ch := range r[1 : len(r)-1] {
			key.WriteByte('0' + byte(numeral[ch]))
		}
		key.WriteRune(r[len(r)-1])
		return key.String()
	}
	total, digit, prevUnit := 0, 0, 10000
	for i, ch := range r[1 : len(r)-1] {
		switch ch {
		case '十', '百', '千':
			unit := numeral[ch]
			if i == 0 && unit == 10 {
				digit = 1
			}
			if unit >= prevUnit || digit == 0 {
				return marker
			}
			total += digit * unit
			digit, prevUnit = 0, unit
		case '零', '〇':
			if digit != 0 {
				return marker
			}
		default:
			if digit != 0 {
				return marker
			}
			digit = numeral[ch]
		}
	}
	return "第" + strconv.Itoa(total+digit) + string(r[len(r)-1])
}

func numberPrefix(s string) (string, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}

func naturalCompare(a, b string) int {
	padding := 0
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			var x, y string
			x, a = numberPrefix(a)
			y, b = numberPrefix(b)
			// Defer padding until all numbers match, e.g. S01E2 before S1E10.
			if padding == 0 {
				padding = cmp.Compare(len(x), len(y))
			}
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			// Compare by significant length first so even long numbers cannot overflow.
			if len(x) != len(y) {
				return cmp.Compare(len(x), len(y))
			}
			if x != y {
				return strings.Compare(x, y)
			}
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Or(cmp.Compare(len(a), len(b)), padding)
}

func sortBrowseItems(items []browseItem) {
	keys := make(map[string]string, len(items))
	for _, item := range items {
		keys[item.Name] = episodeNumber.ReplaceAllStringFunc(strings.ToLower(item.Name), episodeKey)
	}
	slices.SortFunc(items, func(a, b browseItem) int {
		if a.Directory != b.Directory {
			if a.Directory {
				return -1
			}
			return 1
		}
		return cmp.Or(naturalCompare(keys[a.Name], keys[b.Name]), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
}
