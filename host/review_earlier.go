package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/host/output"
)

// earlierOriginalFlag is the filter of `kapi status --review` that lists the
// approved translations made for an earlier version of the original.
const earlierOriginalFlag = "earlier-original"

// earlierApproval is an approved translation that was made for an earlier
// version of the original and approved beside the one the file has now. The
// approval counts: the record does not show whether the person read both.
type earlierApproval struct {
	Locale     string `json:"locale"`
	File       string `json:"file"`
	Key        string `json:"key"`
	Relative   string `json:"relative,omitempty"`
	Collection string `json:"collection,omitempty"`
	// Ref and Rev are what a decision on the translation is sent with: the
	// reference, and the revision for if_match.
	Ref change.Ref `json:"ref"`
	Rev string     `json:"rev"`
	// EarlierSource is the original the translation was made for. It is empty
	// where the content memory has no entry with that text.
	EarlierSource string `json:"earlier_source,omitempty"`
	Source        string `json:"source"`
	Target        string `json:"target"`
	// ApprovedBy is empty for the person at this computer.
	ApprovedBy string `json:"approved_by,omitempty"`
	ApprovedAt string `json:"approved_at,omitempty"`
}

// approvedForEarlier returns the record of the original that the approved
// translation of b was made for, where that is not the one b has now. The
// record is the write that left the translation, or, for a translation with no
// such write, an earlier approval of it. A translation that was also written
// for the original b has now is not one of them.
func (d *reviewedDocument) approvedForEarlier(b *model.Block, approvals func() []state.Entry) (approval reviewedEntry, made saidVersion, ok bool) {
	approval, _, applies := d.grade(b)
	if !applies || approval.status != model.TargetStatusEstablished {
		return reviewedEntry{}, saidVersion{}, false
	}
	read := d.reading(b)
	if w, wrote := d.recordedWrite(b); wrote && w.blessesTarget(read) {
		return approval, saidVersion{w, blockKey(b)}, w.gradeBasis(read) == basisStale
	}
	for _, e := range approvals() {
		before, decided := decisionEntry(e.State)
		if decided && !e.Revoked && before.status == model.TargetStatusEstablished &&
			before.blessesTarget(read) && before.gradeBasis(read) == basisStale {
			return approval, saidVersion{before, e.State.Unit}, true
		}
	}
	return reviewedEntry{}, saidVersion{}, false
}

// earlierApprovals lists the approved translations of the units that were made
// for an earlier version of the original, in the order of the units.
func (a *App) earlierApprovals(ctx context.Context, proj *project.KapiProject, projectPath string, units []VerifyUnit, opts ReviewQueueOptions, unread *UnreadSet) ([]earlierApproval, error) {
	root := filepath.Dir(projectPath)
	out := []earlierApproval{}
	reviewed, err := a.loadReviewedCorrections(ctx, proj, root)
	if err != nil || len(reviewed.byUnit) == 0 {
		return out, err
	}
	st, err := a.OpenProjectState(ctx, root)
	if err != nil {
		return nil, err
	}
	wanted := make([]VerifyUnit, 0, len(units))
	for _, u := range units {
		if opts.wants(u.Locale) {
			wanted = append(wanted, u)
		}
	}
	docs := a.documentIndexOrEmpty(ctx, root)
	versions := a.newTextVersions(projectPath, a.ReviewMemory(ctx, root))
	err = a.eachTranslation(ctx, root, wanted, unread, func(u VerifyUnit, blocks []*model.Block, over Overlaid) error {
		loc := model.LocaleID(u.Locale)
		scope := docs.Scope(root, u.SourcePath)
		recorded := reviewed.document(scope, blocks, u.Locale)
		recorded.guessed = over.Guessed
		ledger := documentApprovals{ctx: ctx, st: st, scopes: []string{scope, blockstore.SourceNamespace(root, u.SourcePath)}, locale: loc}
		var versioned *versionedDocument
		for _, b := range blocks {
			if !b.Translatable {
				continue
			}
			unit, _ := recorded.decisions.Recorded(blockKey(b))
			approval, made, ok := recorded.approvedForEarlier(b, func() []state.Entry { return ledger.of(unit) })
			if ledger.err != nil {
				return ledger.err
			}
			if !ok {
				continue
			}
			if versioned == nil {
				versioned = newVersionedDocument(recorded, a.FormatReg.NamesBlocksByKey(registry.FormatID(u.SourceFormat)))
			}
			row := earlierApproval{
				Locale: u.Locale, File: u.DisplayPath, Key: blockKey(b), Relative: relativeToRoot(root, u.SourcePath),
				Collection: u.Collection, Rev: recorded.reading(b).Revision,
				Source: model.RunsDisplayText(b.SourceRuns()), Target: model.RunsDisplayText(b.TargetRuns(loc)),
				ApprovedBy: approval.by, ApprovedAt: approval.at,
			}
			row.Ref = ReviewQueueRef(ReviewQueueItem{Locale: row.Locale, File: row.File, Relative: row.Relative, Key: row.Key})
			if versions.memory != nil {
				before, found, err := versions.worded(ctx, versioned, b, made)
				if err != nil {
					return err
				}
				if found {
					row.EarlierSource = model.RunsDisplayText(before.Entry.Variant(reviewed.source))
				}
			}
			out = append(out, row)
		}
		return nil
	})
	return out, err
}

// documentApprovals reads the decisions the ledger has for one document in one
// language, once, for the first unit that needs them.
type documentApprovals struct {
	ctx    context.Context
	st     *state.WorkStore
	scopes []string
	locale model.LocaleID
	byUnit map[string][]state.Entry
	err    error
}

// of returns the decisions on a unit, most recent first.
func (l *documentApprovals) of(unit string) []state.Entry {
	if l.byUnit == nil && l.err == nil {
		l.byUnit = map[string][]state.Entry{}
		for _, scope := range l.scopes {
			entries, err := l.st.EntriesInScope(l.ctx, scope)
			if l.err = errors.Join(l.err, err); err != nil {
				break
			}
			for _, e := range entries {
				if e.State.Variant.Locale == l.locale {
					l.byUnit[e.State.Unit] = append(l.byUnit[e.State.Unit], e)
				}
			}
		}
	}
	return l.byUnit[unit]
}

// earlierOriginalOutput is the structured result of `kapi status --review
// --earlier-original`.
type earlierOriginalOutput struct {
	Project  string            `json:"project,omitempty"`
	Approved []earlierApproval `json:"approved"`
	// Warnings are about the declared files the listing could not read
	// (check.WarningFormatNoReader).
	Warnings []check.Warning `json:"warnings,omitempty"`
	// limit is how many translations the text form lists; zero lists every one
	// (output.TextLimit).
	limit int
}

// FormatText writes each translation with both originals under it.
func (o earlierOriginalOutput) FormatText(w io.Writer) error {
	defer writeSetAside(w, o.Warnings)
	if len(o.Approved) == 0 {
		fmt.Fprintln(w, "No approved translation was made for an earlier version of its original.")
		return nil
	}
	count := "1 approved translation was"
	if n := len(o.Approved); n > 1 {
		count = fmt.Sprintf("%d approved translations were", n)
	}
	fmt.Fprintf(w, "%s made for an earlier version of the original:\n", count)
	shown := len(o.Approved)
	if output.Summarized(o.limit, shown) {
		shown = o.limit
	}
	for _, it := range o.Approved[:shown] {
		earlier := it.EarlierSource
		if earlier == "" {
			earlier = "(this text is not in the content memory)"
		}
		approved := it.ApprovedAt
		if at, err := time.Parse(time.RFC3339, approved); err == nil {
			approved = at.UTC().Format("2006-01-02 15:04 UTC")
		}
		if it.ApprovedBy != "" {
			approved += " by " + it.ApprovedBy
		}
		fmt.Fprintf(w, "\n%s  %s:%s\n", it.Locale, it.File, it.Key)
		for _, line := range [][2]string{{"made for", earlier}, {"original", it.Source}, {"translation", it.Target}, {"approved", approved}} {
			fmt.Fprintf(w, "  %-11s  %s\n", line[0], strings.ReplaceAll(line[1], "\n", "\n"+strings.Repeat(" ", 15)))
		}
	}
	fmt.Fprintln(w)
	if notShown := len(o.Approved) - shown; notShown > 0 {
		output.WriteNotShown(w, notShown, "translation", "translations")
		fmt.Fprintln(w)
	}
	first := o.Approved[0]
	reject, err := json.Marshal(change.Set{Ops: []change.Op{{Kind: change.KindDecide, At: first.Ref, IfMatch: first.Rev, Body: &change.Decide{Outcome: change.OutcomeReject}}}})
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "Reject a translation that no longer fits, and the next `kapi up` makes a new draft. Leave the others as they are: their approvals count.")
	fmt.Fprintln(w, "To reject the first one, save this line as reject.json and run `kapi apply reject.json`:")
	fmt.Fprintf(w, "\n%s\n", reject)
	return nil
}
