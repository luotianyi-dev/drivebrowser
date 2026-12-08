package browser

import (
	"cmp"
	"slices"
	"strings"
)

type ordering struct {
	column     string
	descending bool
}

func (o ordering) sort(entries []entry) {
	slices.SortStableFunc(entries, func(a, b entry) int {
		if a.Type == "folder" && b.Type != "folder" {
			return -1
		}
		if a.Type != "folder" && b.Type == "folder" {
			return 1
		}
		if o.column == "size" {
			switch {
			case a.Size == nil && b.Size != nil:
				return 1
			case a.Size != nil && b.Size == nil:
				return -1
			case a.Size != nil && b.Size != nil && *a.Size != *b.Size:
				return o.direction(cmp.Compare(*a.Size, *b.Size))
			}
			return compareNames(a.Name, b.Name)
		}
		return o.direction(compareNames(a.Name, b.Name))
	})
}

func (o ordering) direction(result int) int {
	if o.descending {
		return -result
	}
	return result
}

func (o ordering) linkFor(column string) string {
	direction := "asc"
	if o.column == column && !o.descending {
		direction = "desc"
	}
	return "?sort=" + column + "&order=" + direction
}

func (o ordering) ariaSort(column string) string {
	if o.column != column {
		return "none"
	}
	if o.descending {
		return "descending"
	}
	return "ascending"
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
