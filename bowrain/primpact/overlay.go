package primpact

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/forge"
)

// OverlayCheckName is the name of the check run that shows an overlay's
// state on its pull request: what content memory filled in the files the
// pull request changes, and what the project's checks found there.
const OverlayCheckName = "Bowrain preview"

// OverlayLanguage is one target language of an overlay. The counts cover
// the blocks of the files the overlay holds, which are the files its change
// alters.
type OverlayLanguage struct {
	Locale        string
	Translated    int
	Total         int
	FailingChecks int
}

// OverlayReport is an overlay's state, shown as a check run on its pull
// request. Nothing in an overlay is drafted with AI, so a block content
// memory did not fill is translated once the change reaches main.
type OverlayReport struct {
	ProjectName string
	OverlayURL  string
	Languages   []OverlayLanguage
}

// Conclusion is the check run conclusion: success when every language is
// translated and passes its checks, neutral otherwise. The check never
// fails: pending translations never block a pull request.
func (r OverlayReport) Conclusion() string {
	for _, l := range r.Languages {
		if l.Translated < l.Total || l.FailingChecks > 0 {
			return "neutral"
		}
	}
	return "success"
}

// Title is the one-line check run title.
func (r OverlayReport) Title() string {
	open, failing := 0, 0
	for _, l := range r.Languages {
		open += l.Total - l.Translated
		failing += l.FailingChecks
	}
	switch {
	case len(r.Languages) == 0:
		return "No target languages"
	case open == 0 && failing == 0:
		return "Translated from content memory, checks pass"
	}
	var parts []string
	if open > 0 {
		parts = append(parts, plural(open, "block", "blocks")+" left for main")
	}
	if failing > 0 {
		parts = append(parts, plural(failing, "block fails", "blocks fail")+" a check")
	}
	return strings.Join(parts, ", ")
}

// CheckOutput is the check run's title and summary.
func (r OverlayReport) CheckOutput() forge.CheckRunOutput {
	var b strings.Builder
	b.WriteString("Content memory filled what it holds for the files this pull request changes. ")
	b.WriteString("Nothing is drafted with AI here: the rest is translated once the change reaches main.\n\n")
	if len(r.Languages) > 0 {
		b.WriteString("| Language | Translated | Left for main | Failing checks |\n|---|---:|---:|---:|\n")
		for _, l := range r.Languages {
			fmt.Fprintf(&b, "| %s | %d of %d | %d | %d |\n", l.Locale, l.Translated, l.Total, l.Total-l.Translated, l.FailingChecks)
		}
	}
	if r.OverlayURL != "" {
		fmt.Fprintf(&b, "\n[Open the preview in %s](%s)\n", r.ProjectName, r.OverlayURL)
	}
	return forge.CheckRunOutput{Title: r.Title(), Summary: b.String()}
}
