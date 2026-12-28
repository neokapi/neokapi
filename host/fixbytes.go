package host

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/container"
	"github.com/neokapi/neokapi/core/safeio"
)

// keepsOtherBytes reports whether the file a preview would write differs from
// original only in the words the previewed fixes replace. The preview returns
// the content the file would have (change.Set.WithContent), which must have the
// digest the preview reports. A preview that writes nothing keeps every byte.
// One that writes more than one file, or returns no content, is not shown to
// keep them.
//
// A file that is a ZIP package, such as a Word, PowerPoint or Excel file, is
// compared part by part (onlyPairsDifferInZip).
func keepsOtherBytes(original []byte, ops []docFixOp, preview *change.Result) bool {
	var written []change.DocResult
	for _, d := range preview.Docs {
		if d.After != nil {
			written = append(written, d)
		}
	}
	if len(written) == 0 {
		return true
	}
	if len(written) > 1 || written[0].Content == nil {
		return false
	}
	after := written[0].Content
	sum := sha256.Sum256(after)
	if "sha256:"+hex.EncodeToString(sum[:]) != *written[0].After {
		return false
	}
	var pairs []FixPair
	for i, o := range ops {
		if i < len(preview.Ops) && preview.Ops[i].Status != change.OpPreviewed {
			continue
		}
		body, ok := o.op.Body.(*change.ReplaceText)
		if !ok || len(body.Edits) != 1 || o.from == "" {
			return false
		}
		pairs = append(pairs, FixPair{From: o.from, To: body.Edits[0].Text})
	}
	if container.Detect(original) == container.KindZip {
		return onlyPairsDifferInZip(original, after, pairs)
	}
	return onlyPairsDiffer(string(original), string(after), pairs)
}

// onlyPairsDiffer reports whether after is before with each pair's From
// replaced by its To once, in some order, and nothing else changed.
func onlyPairsDiffer(before, after string, pairs []FixPair) bool {
	left, ok := takePairs(before, after, pairs, false)
	return ok && len(left) == 0
}

// onlyPairsDifferInZip reports whether after is the ZIP package before with
// each pair's From replaced by its To once, and nothing else changed: the same
// parts in the same order, each with the same content except for the replaced
// words. In an XML part the words are matched in its text (matchXML), so an
// escaped character counts as the character, and tags may divide the words.
//
// The compressed bytes and the times of the entries are not compared.
func onlyPairsDifferInZip(before, after []byte, pairs []FixPair) bool {
	a, err := zip.NewReader(bytes.NewReader(before), int64(len(before)))
	if err != nil {
		return false
	}
	b, err := zip.NewReader(bytes.NewReader(after), int64(len(after)))
	if err != nil || len(a.File) != len(b.File) || a.Comment != b.Comment {
		return false
	}
	limits := safeio.ZipLimits{}
	if limits.CheckReader(a) != nil || limits.CheckReader(b) != nil {
		return false
	}
	was, now := limits.NewGuard(), limits.NewGuard()
	left := pairs
	for i, f := range a.File {
		g := b.File[i]
		if f.Name != g.Name {
			return false
		}
		x, err := was.ReadEntry(f)
		if err != nil {
			return false
		}
		y, err := now.ReadEntry(g)
		if err != nil {
			return false
		}
		if bytes.Equal(x, y) {
			if f.Method != g.Method {
				return false
			}
			continue
		}
		rest, ok := takePairs(string(x), string(y), left, false)
		if !ok && isXMLPart(x) {
			rest, ok = takePairs(string(x), string(y), left, true)
		}
		if !ok {
			return false
		}
		left = rest
	}
	return len(left) == 0
}

// isXMLPart reports whether a part of a package starts as an XML document does.
func isXMLPart(part []byte) bool {
	head := bytes.TrimLeft(bytes.TrimPrefix(part, []byte("\uFEFF")), " \t\r\n")
	return bytes.HasPrefix(head, []byte("<"))
}

// takePairs accounts for each difference between before and after with one of
// pairs, whose From stands in before where its To stands in after. It returns
// the pairs it did not need, and false when a difference is none of theirs. At
// each point where the two texts part, the pair that accounts for the
// difference is the one whose words start closest to that point. With markup,
// the words are matched in the text of an XML document (matchXML).
func takePairs(before, after string, pairs []FixPair, markup bool) ([]FixPair, bool) {
	match := matchPlain
	if markup {
		match = matchXML
	}
	left := slices.Clone(pairs)
	i, j := 0, 0
	for before[i:] != after[j:] {
		m := commonPrefix(before[i:], after[j:])
		pick, at, from, to := -1, -1, 0, 0
		for n, p := range left {
			if p.From == "" {
				return left, false
			}
			first := firstStart(before, i, i+m, p.From, markup)
			for k := i + m; k >= first && k > at; k-- {
				if f, t, ok := match(before[k:], after[j+(k-i):], p); ok {
					pick, at, from, to = n, k, f, t
					break
				}
			}
		}
		if pick < 0 {
			return left, false
		}
		j += at - i + to
		i = at + from
		left = slices.Delete(left, pick, pick+1)
	}
	return left, true
}

// firstStart is the first position, from floor on, where words can start when
// the text differs at diff: the words end there or after it. In markup a
// character may be written as a reference of several bytes, and tags among the
// words take no room.
func firstStart(s string, floor, diff int, words string, markup bool) int {
	if !markup {
		return max(floor, diff-len(words))
	}
	const longestReference = 10 // "&#x10FFFF;"
	k := diff
	for room := longestReference * len(words); k > floor && room > 0; {
		if s[k-1] == '>' {
			if open := strings.LastIndexByte(s[floor:k], '<'); open >= 0 {
				k = floor + open
				continue
			}
		}
		k--
		room--
	}
	return k
}

// matchPlain reports how many bytes of before p.From covers, and how many of
// after p.To covers, where both start as they are written.
func matchPlain(before, after string, p FixPair) (from, to int, ok bool) {
	return len(p.From), len(p.To), strings.HasPrefix(before, p.From) && strings.HasPrefix(after, p.To)
}

// matchXML is matchPlain in an XML document: a character may be written as a
// character reference, and tags may divide the words. The tags must be the same
// in before and after and in the same order, so "Fjord</t><t> Book" is
// "Fjord Book" and may become "Fjord</t><t>book" or "Fjordbook</t><t>".
func matchXML(before, after string, p FixPair) (from, to int, ok bool) {
	was, from, ok := spellXML(before, p.From)
	if !ok || strings.HasPrefix(before, "<") {
		return 0, 0, false
	}
	now, to, ok := spellXML(after, p.To)
	if !ok || len(now) > len(was) || !slices.Equal(now, was[:len(now)]) {
		return 0, 0, false
	}
	for _, tag := range was[len(now):] {
		if !strings.HasPrefix(after[to:], tag) {
			return 0, 0, false
		}
		to += len(tag)
	}
	return from, to, true
}

// spellXML reads words at the start of s and returns the tags among and before
// them and the length of it all. It is false when s starts with other words.
func spellXML(s, words string) (tags []string, n int, ok bool) {
	for words != "" {
		if n >= len(s) {
			return nil, 0, false
		}
		if s[n] == '<' {
			end := tagEnd(s[n:])
			if end < 0 {
				return nil, 0, false
			}
			tags = append(tags, s[n:n+end])
			n += end
			continue
		}
		char, size := s[n:], 0
		if s[n] == '&' {
			end := strings.IndexByte(s[n:], ';')
			if end < 0 {
				return nil, 0, false
			}
			char, size = html.UnescapeString(s[n:n+end+1]), end+1
		}
		r, length := utf8.DecodeRuneInString(char)
		if want, _ := utf8.DecodeRuneInString(words); r != want || size > 0 && length != len(char) {
			return nil, 0, false
		}
		n += max(size, length)
		words = words[length:]
	}
	return tags, n, true
}

// tagEnd is the length of the tag, comment, CDATA section or instruction that
// starts s, or -1 when it does not end.
func tagEnd(s string) int {
	for _, kind := range [][2]string{{"<!--", "-->"}, {"<![CDATA[", "]]>"}, {"<?", "?>"}} {
		if strings.HasPrefix(s, kind[0]) {
			end := strings.Index(s, kind[1])
			if end < 0 {
				return -1
			}
			return end + len(kind[1])
		}
	}
	quote := byte(0)
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i + 1
		}
	}
	return -1
}

// commonPrefix is the length in bytes of the prefix a and b share.
func commonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
