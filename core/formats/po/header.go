package po

import (
	"bufio"
	"io"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

var _ format.TranslationLanguages = (*Reader)(nil)

// TranslationLanguages names the language the catalog's header declares, which
// can be the source language.
func (r *Reader) TranslationLanguages(in io.Reader) ([]model.LocaleID, error) {
	lang, err := headerLanguage(in)
	if err != nil || lang == "" {
		return nil, err
	}
	return []model.LocaleID{lang}, nil
}

// headerLanguage returns the language a catalog's header declares, as a
// canonical locale, or "" when the header declares none or names no language
// a locale can hold. The error is that of reading in.
func headerLanguage(in io.Reader) (model.LocaleID, error) {
	value, err := headerField(in, "Language")
	if err != nil || value == "" {
		return "", err
	}
	id, err := locale.Canonical(value)
	if err != nil {
		return "", nil //nolint:nilerr // no language a locale can hold
	}
	return id, nil
}

// headerField is the value of a field of a catalog's header, the entry with an
// empty msgid that opens it. Empty when the catalog has no header or the header
// no such field. The error is that of reading in, which goes on to the end of
// the header: a long list of translators in comments can come before it.
func headerField(in io.Reader, field string) (string, error) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 4096), int(safeio.DefaultMaxBytes))
	value := scanHeaderField(sc, field)
	return value, sc.Err()
}

func scanHeaderField(sc *bufio.Scanner, field string) string {
	const (
		before = iota // before the header's msgid
		msgid         // in its msgid
		msgstr        // in its msgstr
	)
	var header strings.Builder
	state := before
scan:
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), format.UTF8BOM))
		switch {
		case state == before && (line == "" || strings.HasPrefix(line, "#")):
		case state == before && line == `msgid ""`:
			state = msgid
		case state == before:
			return ""
		case strings.HasPrefix(line, `"`):
			v, err := strconv.Unquote(line)
			if err != nil || (state == msgid && v != "") {
				// A msgid continued on the lines after an empty first line
				// opens an entry, not a header.
				return ""
			}
			header.WriteString(v)
		case state == msgid && strings.HasPrefix(line, "msgstr "):
			v, err := strconv.Unquote(strings.TrimSpace(strings.TrimPrefix(line, "msgstr ")))
			if err != nil {
				return ""
			}
			header.WriteString(v)
			state = msgstr
		case state == msgstr:
			break scan
		default:
			return ""
		}
	}
	if state != msgstr {
		return ""
	}
	for l := range strings.SplitSeq(header.String(), "\n") {
		name, value, ok := strings.Cut(l, ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), field) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
