package model

import (
	"strconv"
	"strings"
)

// ListNumbering is how the numbers of a list are written.
type ListNumbering string

const (
	NumberDecimal    ListNumbering = "decimal"     // 1, 2, 3
	NumberLowerAlpha ListNumbering = "lower-alpha" // a, b, c
	NumberUpperAlpha ListNumbering = "upper-alpha" // A, B, C
	NumberLowerRoman ListNumbering = "lower-roman" // i, ii, iii
	NumberUpperRoman ListNumbering = "upper-roman" // I, II, III
)

// maxRoman is the largest number that Roman numerals write.
const maxRoman = 3999

// Number writes n. A number that the letters or the numerals have no sign for,
// such as 0, is written in digits, as a browser does it.
func (l ListNumbering) Number(n int) string {
	switch l {
	case NumberLowerAlpha, NumberUpperAlpha:
		if n > 0 {
			return caseOf(alphabetic(n), l == NumberUpperAlpha)
		}
	case NumberLowerRoman, NumberUpperRoman:
		if n > 0 && n <= maxRoman {
			return caseOf(roman(n), l == NumberUpperRoman)
		}
	}
	return strconv.Itoa(n)
}

func caseOf(s string, upper bool) string {
	if upper {
		return strings.ToUpper(s)
	}
	return s
}

// alphabetic counts a to z, then aa, ab and so on.
func alphabetic(n int) string {
	var letters [14]byte // the largest int has 14 letters
	i := len(letters)
	for ; n > 0; n = (n - 1) / 26 {
		i--
		letters[i] = byte('a' + (n-1)%26)
	}
	return string(letters[i:])
}

func roman(n int) string {
	var sb strings.Builder
	for _, numeral := range []struct {
		value int
		sign  string
	}{
		{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"}, {100, "c"}, {90, "xc"},
		{50, "l"}, {40, "xl"}, {10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"},
	} {
		for ; n >= numeral.value; n -= numeral.value {
			sb.WriteString(numeral.sign)
		}
	}
	return sb.String()
}
