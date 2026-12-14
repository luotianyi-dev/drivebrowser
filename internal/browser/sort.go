package browser

import (
	"cmp"
	"slices"
	"strings"
)

func sortDefault(entries []entry) {
	slices.SortStableFunc(entries, func(a, b entry) int {
		if a.Type == "folder" && b.Type != "folder" {
			return -1
		}
		if a.Type != "folder" && b.Type == "folder" {
			return 1
		}
		return compareNames(a.Name, b.Name)
	})
}

func compareNames(left, right string) int {
	a, b := strings.ToLower(left), strings.ToLower(right)
	for len(a) > 0 && len(b) > 0 {
		if isDigit(a[0]) && isDigit(b[0]) {
			an, bn := digitPrefix(a), digitPrefix(b)
			az, bz := strings.TrimLeft(an, "0"), strings.TrimLeft(bn, "0")
			if result := cmp.Compare(len(az), len(bz)); result != 0 {
				return result
			}
			if result := strings.Compare(az, bz); result != 0 {
				return result
			}
			a, b = a[len(an):], b[len(bn):]
			continue
		}
		if result := cmp.Compare(a[0], b[0]); result != 0 {
			return result
		}
		a, b = a[1:], b[1:]
	}
	if result := cmp.Compare(len(a), len(b)); result != 0 {
		return result
	}
	return strings.Compare(left, right)
}

func digitPrefix(value string) string {
	i := 0
	for i < len(value) && isDigit(value[i]) {
		i++
	}
	return value[:i]
}

func isDigit(value byte) bool { return value >= '0' && value <= '9' }
