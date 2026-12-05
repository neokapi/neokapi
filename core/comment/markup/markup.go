// Package markup holds what the comments of markup languages share, whichever
// provider located them: `<!-- -->` in XML, HTML and Markdown, and `{/* */}` in
// MDX. It projects the prose a comment holds, and holds the directive forms
// tools read in more than one of those languages.
//
// Where a comment starts and ends is each language's own business, since XML
// and HTML close a comment by different rules. A provider hands this package
// what sits between the markers.
package markup

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// The markers that open and close a markup comment.
const (
	Open  = "<!--"
	Close = "-->"
)

// Placeholder type and subtype for a line of markup inside a comment.
const (
	PhCode    = "code"
	SubMarkup = "markup"
)

// Blank reports whether a comment holds nothing but whitespace.
func Blank(inner string) bool { return strings.TrimSpace(inner) == "" }

// Runs projects what a comment holds into runs. Each line is trimmed and blank
// lines at either edge are dropped. A line that is itself markup, such as an
// element commented out, becomes a placeholder, so no check reads it as a
// sentence.
func Runs(inner string) []model.Run {
	lines := strings.Split(inner, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	first, last := 0, len(lines)
	for first < last && lines[first] == "" {
		first++
	}
	for last > first && lines[last-1] == "" {
		last--
	}
	var runs []model.Run
	text := func(s string) {
		if n := len(runs); n > 0 && runs[n-1].Text != nil {
			runs[n-1].Text.Text += s
			return
		}
		runs = append(runs, model.TextR(s))
	}
	ids := 0
	for i, line := range lines[first:last] {
		if i > 0 {
			text("\n")
		}
		if !isMarkup(line) {
			if line != "" {
				text(line)
			}
			continue
		}
		ids++
		runs = append(runs, model.PhR(model.PlaceholderRun{
			ID: "m" + strconv.Itoa(ids), Type: PhCode, SubType: SubMarkup, Data: line,
		}))
	}
	return runs
}

// isMarkup reports a line that opens with a tag and closes with one.
func isMarkup(line string) bool {
	if len(line) < 3 || line[0] != '<' || line[len(line)-1] != '>' {
		return false
	}
	c := line[1]
	return c == '/' || c == '?' || c == '!' || (c|0x20 >= 'a' && c|0x20 <= 'z')
}

// DirectiveForm is one kind of comment a tool reads as an instruction.
type DirectiveForm struct {
	// Name is recorded as the exclusion's form.
	Name string
	// Match receives what the comment holds, trimmed.
	Match func(body string) bool
}

// Classify returns the name of the first form the comment matches.
func Classify(inner string, forms []DirectiveForm) (string, bool) {
	body := strings.TrimSpace(inner)
	for _, f := range forms {
		if f.Match(body) {
			return f.Name, true
		}
	}
	return "", false
}

// PrettierIgnore is Prettier's instruction to leave what follows as written:
// `prettier-ignore`, and the `prettier-ignore-start`, `prettier-ignore-end` and
// `prettier-ignore-attribute` forms.
var PrettierIgnore = DirectiveForm{Name: "prettier-ignore", Match: func(b string) bool {
	return b == "prettier-ignore" || strings.HasPrefix(b, "prettier-ignore-")
}}

// FormatterToggle is the JetBrains IDEs' `@formatter:off` and `@formatter:on`,
// which turn the formatter off and on around what they enclose.
var FormatterToggle = DirectiveForm{Name: "formatter", Match: func(b string) bool {
	return b == "@formatter:off" || b == "@formatter:on"
}}

// suppressRe is a JetBrains suppression: the keyword and a comma-separated list
// of inspection ids, which are written in upper camel case.
var suppressRe = regexp.MustCompile(`^(suppress|noinspection)\s+[A-Z][A-Za-z0-9]*(\s*,\s*[A-Z][A-Za-z0-9]*)*$`)

// Suppress is the JetBrains IDEs' `suppress` and `noinspection`, which silence
// the named inspections, as in `<!--suppress AndroidLintUnusedResources -->`.
var Suppress = DirectiveForm{Name: "suppress", Match: suppressRe.MatchString}

// resharperRe is ReSharper's `disable` or `restore`, optionally `once`.
var resharperRe = regexp.MustCompile(`^ReSharper (disable|restore)\b`)

// ReSharper is ReSharper's instruction to disable or restore inspections.
var ReSharper = DirectiveForm{Name: "ReSharper", Match: resharperRe.MatchString}

// HTMLComment are the forms a tool reads in a comment written `<!-- -->`.
// Every format whose comments carry that syntax classifies with these, and adds
// only what its own syntax or ecosystem needs: HTML adds conditional comments
// and server-side includes, Markdown and MDX add Docusaurus's truncate marker.
var HTMLComment = []DirectiveForm{
	Markdownlint, PrettierIgnore, FormatterToggle, Suppress, KapiRules, VoicePointer, GeneratedRegion,
}

// KapiRules is kapi's mark on the agent rules files it owns
// (`<!-- kapi:owned ... -->`), and the bounds of the section earlier versions
// of kapi wrote into AGENTS.md and CLAUDE.md, from `<!-- kapi:rules -->` to
// `<!-- /kapi:rules -->` (core/agentrules).
var KapiRules = DirectiveForm{Name: "kapi:rules", Match: func(b string) bool {
	return strings.HasPrefix(b, "kapi:rules") || strings.HasPrefix(b, "/kapi:rules") || strings.HasPrefix(b, "kapi:owned")
}}

// VoicePointer bounds the voice pointer earlier versions of kapi wrote into
// an agent instructions file, from `<!-- kapi:voice -->` to
// `<!-- /kapi:voice -->`. Setting up the rules files takes it out.
var VoicePointer = DirectiveForm{Name: "kapi:voice", Match: func(b string) bool {
	return strings.HasPrefix(b, "kapi:voice") || strings.HasPrefix(b, "/kapi:voice")
}}

// regionRe is a generated region's marker.
var regionRe = regexp.MustCompile(`^(BEGIN|END)\s*:\s*\S`)

// GeneratedRegion bounds content a script replaces, as between
// `<!-- BEGIN:downloads-cli -->` and `<!-- END:downloads-cli -->`. What a script
// writes is never prose a person is held to.
var GeneratedRegion = DirectiveForm{Name: "region", Match: regionRe.MatchString}

// Markdownlint is markdownlint's instruction to turn rules off or on, as in
// `<!-- markdownlint-disable MD033 -->`.
var Markdownlint = DirectiveForm{Name: "markdownlint", Match: func(b string) bool {
	return strings.HasPrefix(b, "markdownlint-")
}}

// Truncate ends the excerpt of a Docusaurus blog post: `<!-- truncate -->` in
// Markdown and `{/* truncate */}` in MDX.
var Truncate = DirectiveForm{Name: "truncate", Match: func(b string) bool {
	return b == "truncate"
}}

// ESLint is an ESLint instruction, which ESLint's MDX support reads in an
// expression comment, as in `{/* eslint-disable */}`.
var ESLint = DirectiveForm{Name: "eslint", Match: func(b string) bool {
	return strings.HasPrefix(b, "eslint-disable") || strings.HasPrefix(b, "eslint-enable") || strings.HasPrefix(b, "eslint ")
}}
