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

// DraftLabel is the pull request label that turns drafting on in the pull
// request's overlay.
const DraftLabel = "bowrain:draft"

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
// request. While drafting is off, nothing in an overlay is drafted with AI,
// so a block content memory did not fill is translated once the change
// reaches main.
type OverlayReport struct {
	ProjectName string
	OverlayURL  string
	Languages   []OverlayLanguage
	// DraftingBy names who turned drafting on, in words anyone may read,
	// such as "github:octocat" or "a workspace member", or is "" while
	// drafting is off.
	DraftingBy string
	// DraftingSuspended says why drafting was suspended, such as a fork
	// pushing after its pull request was labelled, or is "".
	DraftingSuspended string
	// DraftingRefusedBy is the login of a person whose DraftLabel turned
	// nothing on, because they are not a workspace member who manages the
	// project, or is "". CanTurnDraftingOn names, by login, members who can.
	DraftingRefusedBy string
	CanTurnDraftingOn []string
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
	case open == 0 && failing == 0 && r.DraftingBy != "":
		return "Translated, checks pass"
	case open == 0 && failing == 0:
		return "Translated from content memory, checks pass"
	}
	var parts []string
	switch {
	case open > 0 && r.DraftingBy != "":
		parts = append(parts, plural(open, "block", "blocks")+" to draft")
	case open > 0:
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
	open := "Left for main"
	if r.DraftingBy != "" {
		fmt.Fprintf(&b, "Drafting is on, turned on by %s. Content memory filled what it holds for the files this pull request changes, and the rest is drafted.\n\n", r.DraftingBy)
		open = "Left to draft"
	} else {
		if r.DraftingRefusedBy != "" {
			fmt.Fprintf(&b, "Drafting is off. @%s added the `%s` label, and only a workspace member who manages this project, "+
				"with their GitHub account linked in Bowrain, turns drafting on with it. ", r.DraftingRefusedBy, DraftLabel)
			if len(r.CanTurnDraftingOn) > 0 {
				fmt.Fprintf(&b, "Any of %s can remove the label and add it again.\n\n", atLogins(r.CanTurnDraftingOn))
			} else {
				b.WriteString("No member who manages this project has linked a GitHub account yet: one can link it under Account settings in Bowrain, then add the label.\n\n")
			}
		}
		if r.DraftingSuspended != "" {
			fmt.Fprintf(&b, "Drafting is suspended: %s. Remove and add the `%s` label again to draft the new content.\n\n", r.DraftingSuspended, DraftLabel)
		}
		b.WriteString("Content memory filled what it holds for the files this pull request changes. ")
		b.WriteString("Nothing is drafted with AI here: the rest is translated once the change reaches main.")
		if r.DraftingRefusedBy == "" {
			fmt.Fprintf(&b, " A member who manages the project can add the `%s` label to draft it here.", DraftLabel)
		}
		b.WriteString("\n\n")
	}
	if len(r.Languages) > 0 {
		fmt.Fprintf(&b, "| Language | Translated | %s | Failing checks |\n|---|---:|---:|---:|\n", open)
		for _, l := range r.Languages {
			fmt.Fprintf(&b, "| %s | %d of %d | %d | %d |\n", l.Locale, l.Translated, l.Total, l.Total-l.Translated, l.FailingChecks)
		}
	}
	if r.OverlayURL != "" {
		fmt.Fprintf(&b, "\n[Open the preview in %s](%s)\n", r.ProjectName, r.OverlayURL)
	}
	return forge.CheckRunOutput{Title: r.Title(), Summary: b.String()}
}

// atLogins writes logins as GitHub mentions, joined with commas and "or".
func atLogins(logins []string) string {
	at := make([]string, len(logins))
	for i, l := range logins {
		at[i] = "@" + l
	}
	if len(at) == 1 {
		return at[0]
	}
	return strings.Join(at[:len(at)-1], ", ") + " or " + at[len(at)-1]
}
