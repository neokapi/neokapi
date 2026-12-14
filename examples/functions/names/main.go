// Command names is an example check function. It reports each place a block
// spells a product name with other letter case than the configured spelling,
// such as "NeoKapi" for "neokapi".
//
// Build it as a function module with mainline Go:
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o names.wasm .
//
// Its tests run the same handler in-process through sdk.Stub.
package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/function/sdk"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// defaultNames is the spelling list used when the declaration passes none.
const defaultNames = "neokapi"

func init() { sdk.HandleCheck(check) }

// main is empty: the module is a reactor, and the host calls its export.
func main() {}

func check(ctx *sdk.Context, req *sdk.CheckRequest) error {
	names := parseNames(ctx.Config["names"])
	if len(names) == 0 {
		return errors.New("config names lists no names")
	}
	count := 0
	for b, err := range req.Blocks() {
		if err != nil {
			return err
		}
		count++
		runs := sdk.SourceRuns(b)
		if req.TargetLocale != "" {
			var ok bool
			if runs, ok = sdk.TargetRuns(b, req.TargetLocale); !ok {
				continue
			}
		}
		for _, tr := range sdk.TextRuns(runs) {
			for _, name := range names {
				for _, m := range misspellings(tr.Text, name) {
					if err := ctx.Report(&functionv1.Finding{
						BlockId:      b.GetId(),
						Locale:       req.TargetLocale,
						Category:     "names",
						Fails:        true,
						Message:      fmt.Sprintf("%q is spelled %q", name, m.text),
						Suggestion:   name,
						Position:     tr.Range(m.start, m.end),
						OriginalText: m.text,
					}); err != nil {
						return err
					}
				}
			}
		}
	}
	ctx.Logf("checked %d blocks for %d names", count, len(names))
	return nil
}

func parseNames(s string) []string {
	if strings.TrimSpace(s) == "" {
		s = defaultNames
	}
	var out []string
	for n := range strings.SplitSeq(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

type match struct {
	start, end int // rune offsets, half-open
	text       string
}

// misspellings returns each whole-word occurrence of name in text, ignoring
// case, whose letters differ from name.
func misspellings(text, name string) []match {
	hay, needle := []rune(text), []rune(name)
	var out []match
	for i := 0; i+len(needle) <= len(hay); i++ {
		cand := string(hay[i : i+len(needle)])
		if !strings.EqualFold(cand, name) {
			continue
		}
		if i > 0 && wordRune(hay[i-1]) {
			continue
		}
		end := i + len(needle)
		if end < len(hay) && wordRune(hay[end]) {
			continue
		}
		if cand != name {
			out = append(out, match{start: i, end: end, text: cand})
		}
		i = end - 1
	}
	return out
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_'
}
