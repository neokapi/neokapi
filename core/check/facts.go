package check

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
)

// FactKind is the kind of a value in a block.
type FactKind string

const (
	// FactNumber is a number, with its unit or its currency when it has one.
	FactNumber FactKind = "number"
	// FactDate is a date, or a month with its year.
	FactDate FactKind = "date"
	// FactTime is a time of day.
	FactTime FactKind = "time"
	// FactVersion is a version, such as v1.6.0.
	FactVersion FactKind = "version"
	// FactLink is a web address or an e-mail address.
	FactLink FactKind = "link"
)

// Fact is one value in the text of a block: a number, a date, a time, a version or an
// address.
type Fact struct {
	Kind FactKind
	// Text is the value as the text writes it.
	Text string
	// Start and End are byte offsets into the text, End exclusive.
	Start, End int

	// quiet marks a number that matches the same number in the other version and is
	// never missing itself: a number word without a unit, and 1 without a unit.
	// "The three outcomes" and "these outcomes" give the same facts, and so do
	// "1 page" and "a page".
	quiet bool
	// n is a number as written, and unit what it counts, nil for none.
	n    float64
	unit *factUnit
	// year, month and day are a date, zero for a part that is not written.
	// eitherWay marks a date that can also be read with its day and its month
	// exchanged.
	year, month, day int
	eitherWay        bool
	// minutes is a time of day in minutes, and halfDay a time that can be in
	// the morning or in the afternoon.
	minutes int
	halfDay bool
	// id is a version or an address, and a number in plain digits.
	id string
}

// factUnit is a unit of measure or a currency. Two units with one base are
// compared by their size.
type factUnit struct {
	base string
	size float64
}

// Facts returns the values in the text of a block, in the order they are written. The
// language determines how digits are read: "1.500" is one thousand five hundred
// in German and one and a half in English. Digits, symbols and addresses are
// read in every language. Number words, months and units in words are read in
// the languages of factWords.
func Facts(text string, language model.LocaleID) []Fact {
	s := &factScan{text: text, left: []byte(text), words: factWordsOf(language), comma: decimalComma(language)}
	s.addresses()
	s.left = []byte(overwrite(string(s.left), placeholderSpans(string(s.left))))
	s.dates()
	s.versions()
	s.times()
	s.numbers()
	if s.words != nil {
		s.singleUnits()
		s.numberWords()
	}
	slices.SortFunc(s.facts, func(a, b Fact) int { return cmp.Compare(a.Start, b.Start) })
	return s.facts
}

// MissingFacts returns the values in facts that are not in other, each value
// once. The two lists can come from two versions of a block, or from a block and
// its translation.
func MissingFacts(facts, other []Fact) []Fact {
	var out []Fact
	for _, f := range facts {
		given := func(by Fact) bool { return f.givenBy(by) }
		if !f.quiet && !slices.ContainsFunc(other, given) && !slices.ContainsFunc(out, given) {
			out = append(out, f)
		}
	}
	return out
}

// givenBy reports whether by gives the value of f. A date gives its year, so
// "in 2027" is given by "3 May 2027", and "3 May 2027" is not given by
// "in 2027".
func (f Fact) givenBy(by Fact) bool {
	switch {
	case f.Kind == FactNumber && by.Kind == FactNumber:
		return f.sameNumber(by)
	case f.Kind == FactNumber && by.Kind == FactDate:
		return f.unit == nil && by.year != 0 && f.n == float64(by.year)
	case f.Kind == FactNumber && by.Kind == FactVersion, f.Kind == FactVersion && by.Kind == FactNumber:
		return f.id != "" && f.id == by.id
	case f.Kind != by.Kind:
		return false
	}
	switch f.Kind {
	case FactDate:
		return f.sameDate(by)
	case FactTime:
		if f.halfDay || by.halfDay {
			return f.minutes%(12*60) == by.minutes%(12*60)
		}
		return f.minutes == by.minutes
	case FactNumber, FactVersion, FactLink:
	}
	return f.id == by.id
}

// sameNumber compares two numbers. A number without a unit is the same as that
// number with one, because "20 to 30 minutes" gives the unit once.
func (f Fact) sameNumber(by Fact) bool {
	if strings.Contains(f.id, "/") || strings.Contains(by.id, "/") {
		return f.id == by.id
	}
	if f.unit == nil || by.unit == nil {
		return nearly(f.n, by.n)
	}
	return f.unit.base == by.unit.base && nearly(f.n*f.unit.size, by.n*by.unit.size)
}

func nearly(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(math.Abs(a), math.Abs(b))
}

func (f Fact) sameDate(by Fact) bool {
	if f.year != 0 && by.year != 0 && f.year != by.year {
		return false
	}
	same := func(day, month int) bool {
		return (day == 0 || day == by.day) && month == by.month
	}
	return same(f.day, f.month) || (f.eitherWay || by.eitherWay) && same(f.month, f.day)
}

// factScan finds the values in the text of one block. Each step reads what the steps before
// it left: the bytes of a value that was found are overwritten in left.
type factScan struct {
	text  string
	left  []byte
	words *factWords
	comma bool
	facts []Fact
}

// add records a value and takes its bytes out of the text.
func (s *factScan) add(start, end int, f Fact) {
	f.Text, f.Start, f.End = s.text[start:end], start, end
	s.facts = append(s.facts, f)
	for i := start; i < end; i++ {
		s.left[i] = termTextFill
	}
}

// each calls add for the matches of pattern that start and end at a word.
func (s *factScan) each(pattern *regexp.Regexp, add func(group func(int) string) (Fact, bool)) {
	left := string(s.left)
	for _, m := range pattern.FindAllStringSubmatchIndex(left, -1) {
		if !startsWord(left, m[0]) || !endsWord(left, m[1]) {
			continue
		}
		f, ok := add(func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return left[m[2*i]:m[2*i+1]]
		})
		if ok {
			s.add(m[0], m[1], f)
		}
	}
}

// startsWord reports whether a value can start at byte i: not inside a word or
// a name such as UTF-8, and not after the full stop of a longer number.
func startsWord(text string, i int) bool {
	r, size := utf8.DecodeLastRuneInString(text[:i])
	if size == 0 {
		return true
	}
	if isWordRune(r) || r == '@' || r == '/' {
		return false
	}
	if r != '-' && r != '.' && r != ',' {
		return true
	}
	before, _ := utf8.DecodeLastRuneInString(text[:i-size])
	if r == '-' {
		return !unicode.IsLetter(before) && before != '_'
	}
	return !isWordRune(before) || r == ','
}

// endsWord reports whether a value can end at byte i.
func endsWord(text string, i int) bool {
	r, size := utf8.DecodeRuneInString(text[i:])
	if size == 0 {
		return true
	}
	if isWordRune(r) {
		return false
	}
	if r == '.' {
		next, _ := utf8.DecodeRuneInString(text[i+size:])
		return !unicode.IsLower(next) && !unicode.IsDigit(next)
	}
	return true
}

func isWordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

var mailPattern = regexp.MustCompile(`[\p{L}\p{Nd}._%+-]+@[\p{L}\p{Nd}-]+(?:\.[\p{L}\p{Nd}-]+)+`)

func (s *factScan) addresses() {
	for _, m := range mailPattern.FindAllStringIndex(s.text, -1) {
		s.add(m[0], m[1], Fact{Kind: FactLink, id: strings.ToLower(s.text[m[0]:m[1]])})
	}
	for _, m := range URLSpans(string(s.left)) {
		s.add(m[0], m[1], Fact{Kind: FactLink, id: addressID(s.text[m[0]:m[1]])})
	}
}

// addressID is a web address without what does not change where it leads: its
// http scheme, the case of its host and a slash at its end.
func addressID(address string) string {
	if scheme, rest, ok := strings.Cut(address, "://"); ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")) {
		address = rest
	}
	host, path, _ := strings.Cut(address, "/")
	return strings.TrimRight(strings.ToLower(host)+"/"+path, "/")
}

var (
	isoDatePattern    = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`)
	slashDatePattern  = regexp.MustCompile(`(\d{1,2})/(\d{1,2})/(\d{4})`)
	dottedDatePattern = regexp.MustCompile(`(\d{1,2})\. ?(\d{1,2})\. ?(\d{4})`)
)

func (s *factScan) dates() {
	date := func(year, month, day string) (Fact, bool) {
		f := Fact{Kind: FactDate, year: whole(year), month: whole(month), day: whole(day)}
		return f, f.month >= 1 && f.month <= 12 && f.day <= 31
	}
	s.each(isoDatePattern, func(g func(int) string) (Fact, bool) { return date(g(1), g(2), g(3)) })
	s.each(slashDatePattern, func(g func(int) string) (Fact, bool) {
		if whole(g(2)) > 12 {
			return date(g(3), g(1), g(2))
		}
		f, ok := date(g(3), g(2), g(1))
		f.eitherWay = f.day <= 12
		return f, ok
	})
	s.each(dottedDatePattern, func(g func(int) string) (Fact, bool) { return date(g(3), g(2), g(1)) })
	if s.words == nil {
		return
	}
	month := func(name string) string {
		return strconv.Itoa(s.words.months[strings.TrimSuffix(strings.ToLower(name), ".")])
	}
	s.each(s.words.dayMonth, func(g func(int) string) (Fact, bool) { return date(g(3), month(g(2)), g(1)) })
	s.each(s.words.monthDay, func(g func(int) string) (Fact, bool) { return date(g(3), month(g(1)), g(2)) })
	s.each(s.words.monthYear, func(g func(int) string) (Fact, bool) { return date(g(2), month(g(1)), "") })
}

// whole is the whole number that a match has in digits, 0 for no match.
func whole(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}

var versionPattern = regexp.MustCompile(`(?i)(v)?(\d+(?:\.\d+)*(?:-?(?:alpha|beta|rc)[.-]?\d*)?)`)

func (s *factScan) versions() {
	s.each(versionPattern, func(g func(int) string) (Fact, bool) {
		id := strings.ToLower(g(2))
		if g(1) == "" && strings.Count(id, ".") < 2 || s.comma && groupedDigits.MatchString(id) {
			return Fact{}, false
		}
		return Fact{Kind: FactVersion, id: id}, true
	})
}

// groupedDigits matches a number with a full stop between its groups of three
// digits, as a language with a decimal comma writes it.
var groupedDigits = regexp.MustCompile(`^\d{1,3}(?:\.\d{3})+$`)

var (
	clockPattern = regexp.MustCompile(`(\d{1,2}):(\d{2})(?:[ \x{a0}\x{202f}]?([AaPp])(?:\.[Mm]\b\.?|[Mm]\b))?`)
	hourPattern  = regexp.MustCompile(`(\d{1,2})[ \x{a0}\x{202f}]?([AaPp])(?:\.[Mm]\b\.?|[Mm]\b)`)
)

func (s *factScan) times() {
	clock := func(hour, minute int, half string) (Fact, bool) {
		if hour > 24 || minute > 59 || half != "" && hour > 12 {
			return Fact{}, false
		}
		switch strings.ToLower(half) {
		case "a":
			hour %= 12
		case "p":
			hour = hour%12 + 12
		}
		return Fact{Kind: FactTime, minutes: hour*60 + minute, halfDay: half == "" && hour >= 1 && hour <= 12}, true
	}
	s.each(clockPattern, func(g func(int) string) (Fact, bool) { return clock(whole(g(1)), whole(g(2)), g(3)) })
	s.each(hourPattern, func(g func(int) string) (Fact, bool) { return clock(whole(g(1)), 0, g(2)) })
}

// numbers finds the numbers in digits, with the sign, the currency and the unit
// beside them.
func (s *factScan) numbers() {
	left := string(s.left)
	for i := 0; i < len(left); {
		r, size := utf8.DecodeRuneInString(left[i:])
		if !unicode.IsDigit(r) {
			i += size
			continue
		}
		n, id, end := readNumber(left, i, s.comma)
		f := Fact{Kind: FactNumber, n: n, id: id}
		start, stop := i, end
		i = end
		if !startsWord(left, start) {
			continue
		}
		if sign, ok := signBefore(left, start); ok {
			start, f.n, f.id = sign, -f.n, "-"+f.id
		}
		near := max(0, start-currencyReach)
		if m := currencyBefore.FindStringSubmatchIndex(left[near:start]); m != nil {
			f.unit, start = currencyUnit(left[near+m[2]:near+m[3]]), near+m[2]
		}
		if m := scaleAfter.FindStringSubmatch(left[stop:]); m != nil && endsWord(left, stop+len(m[0])) {
			scale, known := s.scale(m[1])
			// "5 m" is five metres, and "€5m" five million euros.
			if short := strings.EqualFold(m[1], "m"); known && (!short || f.unit != nil) {
				f.n, f.id, stop = f.n*scale, "", stop+len(m[0])
			}
		}
		if m := endingAfter.FindString(left[stop:]); m != "" && (m != "s" || len(id) == 4) && endsWord(left, stop+len(m)) {
			// "3rd" is a place in an order and "1990s" a decade.
			f.unit, stop = &factUnit{base: "order" + m[:1], size: 1}, stop+len(m)
		}
		if f.unit == nil {
			if unit, to := s.unitAfter(left, stop); unit != nil {
				f.unit, stop = unit, to
			}
		}
		if stop == end && !endsWord(left, stop) {
			continue // a name such as 3D
		}
		f.quiet = f.unit == nil && f.id == "1"
		s.add(start, stop, f)
		i = max(i, stop)
	}
}

var (
	// currencyBefore and currencyAfter match a currency beside a number.
	currencyBefore = regexp.MustCompile(`(?:^|[^\p{L}\p{Nd}])((?:US|CA|AU?|NZ)?\$|€|£|¥|₹|EUR|USD|GBP|NOK|SEK|DKK|CHF|JPY|CNY|INR|AUD|CAD|NZD|PLN|[Kk]r\.?)[ \x{a0}\x{202f}]?$`)
	currencyAfter  = regexp.MustCompile(`^[ \x{a0}\x{202f}]?((?:US|CA|AU?|NZ)?\$|€|£|¥|₹|EUR|USD|GBP|NOK|SEK|DKK|CHF|JPY|CNY|INR|AUD|CAD|NZD|PLN|kr)`)
	scaleAfter     = regexp.MustCompile(`^[ \x{a0}\x{202f}-]?(\p{L}+)`)
	unitAfter      = regexp.MustCompile(`^[ \x{a0}\x{202f}-]?(per cent|\p{L}+/\p{L}+|°?\p{L}+|[%‰°])`)
	endingAfter    = regexp.MustCompile(`^(?:s|st|nd|rd|th)`)
)

// currencyReach is more bytes than the longest currency and the space after it
// have.
const currencyReach = 12

// signBefore reports the start of a minus sign in front of a number: one that
// no word and no other number stands in front of.
func signBefore(text string, start int) (int, bool) {
	r, size := utf8.DecodeLastRuneInString(text[:start])
	if r != '-' && r != '\u2212' {
		return start, false
	}
	before, n := utf8.DecodeLastRuneInString(text[:start-size])
	return start - size, n == 0 || unicode.IsSpace(before) || before == '('
}

func currencyUnit(name string) *factUnit {
	if code, ok := currencies[strings.TrimSuffix(strings.ToLower(name), ".")]; ok {
		name = code
	}
	return &factUnit{base: strings.ToUpper(name), size: 1}
}

// currencies are the codes of the currencies that have a symbol. The kroner of
// Norway, Sweden and Denmark share "kr", so they count as one currency.
var currencies = map[string]string{
	"$": "USD", "us$": "USD", "ca$": "CAD", "a$": "AUD", "au$": "AUD", "nz$": "NZD", "€": "EUR", "£": "GBP", "¥": "JPY", "₹": "INR",
	"nok": "KR", "sek": "KR", "dkk": "KR",
}

// scale is the size of a word such as "million" after a number.
func (s *factScan) scale(word string) (float64, bool) {
	switch word {
	case "k", "K":
		return 1e3, true
	case "m", "M":
		return 1e6, true
	case "bn":
		return 1e9, true
	}
	if s.words == nil {
		return 0, false
	}
	n, ok := s.words.scales[strings.ToLower(word)]
	return n, ok
}

// unitAfter is the unit or the currency that starts at byte i, and where it
// ends.
func (s *factScan) unitAfter(text string, i int) (*factUnit, int) {
	if m := currencyAfter.FindStringSubmatchIndex(text[i:]); m != nil && endsWord(text, i+m[1]) {
		return currencyUnit(text[i+m[2] : i+m[3]]), i + m[1]
	}
	m := unitAfter.FindStringSubmatchIndex(text[i:])
	if m == nil || !endsWord(text, i+m[1]) {
		return nil, i
	}
	name := text[i+m[2] : i+m[3]]
	if u, ok := unitSymbols[name]; ok {
		return &u, i + m[1]
	}
	if s.words != nil {
		if u, ok := s.words.units[strings.ToLower(name)]; ok {
			return &u, i + m[1]
		}
	}
	return nil, i
}

// unitSymbols are the units that every language writes in the same way.
var unitSymbols = map[string]factUnit{
	"ms": {"s", .001}, "s": {"s", 1}, "min": {"s", 60}, "h": {"s", 3600},
	"%": {"%", 1}, "‰": {"%", .1}, "°": {"°", 1}, "°C": {"°C", 1}, "°F": {"°F", 1},
	"kB": {"kB", 1}, "KB": {"kB", 1}, "MB": {"MB", 1}, "GB": {"GB", 1}, "TB": {"TB", 1},
	"mm": {"m", .001}, "cm": {"m", .01}, "m": {"m", 1}, "km": {"m", 1000},
	"g": {"g", 1}, "kg": {"g", 1000}, "px": {"px", 1}, "pt": {"pt", 1},
	"km/h": {"km/h", 1}, "Hz": {"Hz", 1}, "kHz": {"Hz", 1e3}, "MHz": {"Hz", 1e6}, "GHz": {"Hz", 1e9},
}

// maxNumberParts is the most groups and decimals of one number. A row of more
// numbers, such as a table without its borders, is read in several steps.
const maxNumberParts = 8

// readNumber reads the number in digits that starts at byte i: its value, the
// number in plain digits, and where it ends. A single full stop or comma in
// front of three digits separates groups or decimals, by the language. A
// fraction such as 24/7 is one number.
func readNumber(text string, i int, comma bool) (n float64, id string, end int) {
	digits := func(i int) (string, int) {
		var b strings.Builder
		for i < len(text) {
			r, size := utf8.DecodeRuneInString(text[i:])
			d, ok := digitOf(r)
			if !ok {
				break
			}
			b.WriteByte('0' + d)
			i += size
		}
		return b.String(), i
	}
	type part struct {
		sep    rune
		digits string
		end    int
	}
	first, at := digits(i)
	parts := []part{{0, first, at}}
	for len(parts) < maxNumberParts {
		sep, size := utf8.DecodeRuneInString(text[at:])
		if !strings.ContainsRune(".,/ \u00a0\u202f\u2009'\u2019", sep) || size == 0 {
			break
		}
		d, to := digits(at + size)
		if d == "" {
			break
		}
		parts = append(parts, part{sep, d, to})
		at = to
	}
	if len(parts) > 1 && parts[1].sep == '/' {
		k, both := 1, []string{first}
		for ; k < len(parts) && parts[k].sep == '/'; k++ {
			both = append(both, parts[k].digits)
		}
		return 0, strings.Join(both, "/"), parts[k-1].end
	}
	// inList: the number follows a comma or a full stop after another digit,
	// so it is the next one of a list such as "1,2,3".
	inList := i > 0 && (text[i-1] == ',' || text[i-1] == '.')
	for last := len(parts) - 1; last > 0 && !inList; last-- {
		plain, ok := "", true
		for k, p := range parts[:last+1] {
			switch {
			case k == 0:
				plain = p.digits
			case len(p.digits) == 3 && len(first) <= 3 && p.sep != '/' && (k == 1 || p.sep == parts[1].sep) &&
				(last > 1 || !isDecimalSign(p.sep) || (p.sep == ',') != comma):
				plain += p.digits
			case k == last && isDecimalSign(p.sep) && (k == 1 || p.sep != parts[1].sep) &&
				(last+1 == len(parts) || parts[last+1].sep != p.sep):
				plain += "." + p.digits
			default:
				ok = false
			}
		}
		if ok {
			n, _ = strconv.ParseFloat(plain, 64)
			return n, plain, parts[last].end
		}
	}
	n, _ = strconv.ParseFloat(first, 64)
	return n, first, parts[0].end
}

func isDecimalSign(r rune) bool { return r == '.' || r == ',' }

// digitOf is the value of a decimal digit of any script. The digits of a script
// are ten characters in order, and each range of the table starts at a zero.
func digitOf(r rune) (byte, bool) {
	if r >= '0' && r <= '9' {
		return byte(r - '0'), true
	}
	if !unicode.IsDigit(r) {
		return 0, false
	}
	for _, t := range unicode.Digit.R16 {
		if r >= rune(t.Lo) && r <= rune(t.Hi) {
			return byte((r - rune(t.Lo)) % 10), true
		}
	}
	for _, t := range unicode.Digit.R32 {
		if r >= rune(t.Lo) && r <= rune(t.Hi) {
			return byte((r - rune(t.Lo)) % 10), true
		}
	}
	return 0, false
}

var plainWord = regexp.MustCompile(`\p{L}+`)

// numberWords finds the numbers in words. One without a unit only matches a
// number in digits.
func (s *factScan) numberWords() {
	left := string(s.left)
	at := plainWord.FindAllStringIndex(left, -1)
	word := func(i int) string {
		if i >= len(at) {
			return ""
		}
		return strings.ToLower(left[at[i][0]:at[i][1]])
	}
	// joined reports whether only a space or a hyphen is between two words.
	joined := func(i int) bool {
		if i >= len(at) {
			return false
		}
		gap := left[at[i-1][1]:at[i][0]]
		return gap == " " || gap == "-" || gap == "\u00a0"
	}
	// below reads a number below one hundred at word i.
	below := func(i int) (float64, int) {
		n, ok := s.words.numbers[word(i)]
		if !ok {
			return 0, i
		}
		if n >= 20 && joined(i+1) {
			if one, ok := s.words.numbers[word(i+1)]; ok && one > 0 && one < 10 {
				return n + one, i + 2
			}
		}
		return n, i + 1
	}
	for i := 0; i < len(at); {
		n, next := below(i)
		if next == i && s.words.article[word(i)] && joined(i+1) && s.words.scales[word(i+1)] != 0 {
			n, next = 1, i+1
		}
		if next == i {
			if n, ok := s.words.counts[word(i)]; ok {
				s.add(at[i][0], at[i][1], Fact{Kind: FactNumber, n: n, quiet: true})
			}
			i++
			continue
		}
		total := 0.0
		for next < len(at) && joined(next) {
			size := s.words.scales[word(next)]
			if size == 0 {
				break
			}
			n *= size
			next++
			if size >= 1000 {
				total, n = total+n, 0
			}
			from := next
			if joined(from) && word(from) == s.words.and {
				from++
			}
			if from < len(at) && joined(from) {
				if more, to := below(from); to > from {
					n, next = n+more, to
				}
			}
		}
		f := Fact{Kind: FactNumber, n: total + n, quiet: true}
		start, end := at[i][0], at[next-1][1]
		if unit, to := s.unitAfter(left, end); unit != nil {
			f.unit, f.quiet, end = unit, false, to
			for next < len(at) && at[next][0] < end {
				next++
			}
		}
		s.add(start, end, f)
		i = next
	}
}

// singleUnits finds a duration that an article or "one" gives, such as "a
// week". A duration after a number or a word such as "times" is a rate, as in
// "€12 a month" and "3 times a week", and gives no value. "One day" is often a
// moment, so it only matches.
func (s *factScan) singleUnits() {
	left := string(s.left)
	for _, m := range s.words.single.FindAllStringSubmatchIndex(left, -1) {
		if !startsWord(left, m[0]) || !endsWord(left, m[1]) || s.isRate(left, m[0]) {
			continue
		}
		unit := s.words.units[strings.ToLower(left[m[4]:m[5]])]
		s.add(m[0], m[1], Fact{Kind: FactNumber, n: 1, unit: &unit, quiet: strings.EqualFold(left[m[0]:m[1]], s.words.moment)})
	}
}

// isRate reports whether one of the four words in front of byte i is a number or
// a word that counts, in the same part of the sentence.
func (s *factScan) isRate(left string, i int) bool {
	const reach = 80 // bytes, more than four words have
	before := left[max(0, i-reach):i]
	if cut := strings.LastIndexAny(before, ".,;:!?()\n"); cut >= 0 {
		before = before[cut+1:]
	}
	words := strings.Fields(before)
	for _, w := range words[max(0, len(words)-4):] {
		w = strings.ToLower(w)
		if strings.ContainsRune(w, termTextFill) || s.words.rates[w] || s.words.numbers[w] > 1 {
			return true
		}
	}
	return false
}

// decimalComma reports whether a language writes a comma in front of the
// decimals.
func decimalComma(language model.LocaleID) bool {
	l := string(model.NormalizeLocale(language))
	if l == "" || slices.Contains([]string{"de-CH", "de-LI", "it-CH", "es-MX", "es-US", "fr-CH"}, l) {
		return false
	}
	base, _, _ := strings.Cut(l, "-")
	return !slices.Contains([]string{
		"am", "ar", "bn", "cy", "en", "fa", "fil", "ga", "gu", "he", "hi", "ja", "km", "kn", "ko", "ml", "mr", "ms", "mt",
		"my", "ne", "pa", "si", "so", "sw", "ta", "te", "th", "tl", "ur", "yo", "zh", "zu",
	}, base)
}
