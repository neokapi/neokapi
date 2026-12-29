package asciidoc

import (
	"regexp"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// reStartAttr is the first number of a list in an attribute line, `[start=4]`, and
// reNumberStyle how its numbers are written, `[loweralpha]`.
var (
	reStartAttr   = regexp.MustCompile(`[\[,]\s*start\s*=\s*"?(\d{1,9})"?\s*[,\]]`)
	reNumberStyle = regexp.MustCompile(`^\[\s*(arabic|loweralpha|upperalpha|lowerroman|upperroman)\s*[,\]%.#]`)
)

var numberStyles = map[string]model.ListNumbering{
	"arabic": model.NumberDecimal, "loweralpha": model.NumberLowerAlpha, "upperalpha": model.NumberUpperAlpha,
	"lowerroman": model.NumberLowerRoman, "upperroman": model.NumberUpperRoman,
}

// levelNumbers are the numbers of a list by how many dots its items have.
var levelNumbers = []model.ListNumbering{
	model.NumberDecimal, model.NumberLowerAlpha, model.NumberLowerRoman,
	model.NumberUpperAlpha, model.NumberUpperRoman,
}

// listAttrs is what the attribute lines above a list say about its numbers.
type listAttrs struct {
	// start is the first number, 0 when no line sets one.
	start   int
	numbers model.ListNumbering
}

// with adds what a further attribute line says.
func (a listAttrs) with(line string) listAttrs {
	if m := reStartAttr.FindStringSubmatch(line); m != nil {
		a.start, _ = strconv.Atoi(m[1])
	}
	if m := reNumberStyle.FindStringSubmatch(line); m != nil {
		a.numbers = numberStyles[m[1]]
	}
	return a
}

// listNumbers counts the items of a list and of the lists inside it. A list inside
// an item has another marker than the list of that item. attrs is about the outer
// list.
type listNumbers struct {
	attrs listAttrs
	open  []openList
}

type openList struct {
	marker string
	count  int
}

// next returns the number of the item with marker, and "" for one with a bullet.
func (l *listNumbers) next(marker string) string {
	at := len(l.open) - 1
	for at >= 0 && l.open[at].marker != marker {
		at--
	}
	if at < 0 {
		at = len(l.open)
		l.open = append(l.open, openList{marker: marker})
		if at == 0 && l.attrs.start > 0 {
			l.open[0].count = l.attrs.start - 1
		}
	}
	l.open = l.open[:at+1]
	l.open[at].count++
	if marker[0] != '.' {
		return ""
	}
	numbers := levelNumbers[min(len(marker), len(levelNumbers))-1]
	if at == 0 && l.attrs.numbers != "" {
		numbers = l.attrs.numbers
	}
	return numbers.Number(l.open[at].count) + "."
}
