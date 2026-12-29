package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// The recording half of the context surface (the context operations AD).
//
// A recorded convention or wording change is a suggestion that a person
// decides about in review. note and log exist here as well as over MCP
// (context_note, context_session_summary) because the skill drives the
// command line.
//
// Checks report a suggestion from the moment it is recorded, and none fails on
// it. A person's signal establishes it: keeping it in review, a change toward
// it, or the change reaching the default branch (`kapi context sync
// --merged`). Establishing writes the rule into the project's terms store.

func newContextNoteCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "note [what you noticed]",
		Short: "Record what you noticed, or what a person changed",
		Long: `Record one thing that is consistent across this project's files: a
product, feature or plan name as written there, the spelling variety, a word
chosen where writers often choose another, or how the text addresses the
reader. Record it whether or not your own text contains it. Leave alone a
word spelled more than one way in the files (record nothing about it, not
even a note), an interface label, and wording taken from your task.

For a name or word, pass --term with the form found in the files and
--instead-of with the form to avoid: the split form of a one-word name, the other
spelling, or the other word. kapi derives the other forms to avoid: the
spaced, hyphenated and closed spellings of a compound, each part
capitalised. "--term Quickcast --instead-of 'Quick cast'" avoids Quick cast,
Quick-cast and QuickCast. Without --term a note is a fact in prose.

When a person changes wording, record it with --from (what was there), --to
(what replaced it) and --seen-in. A change is evidence about how this project
writes. A person's change toward a rule somebody already suggested is that
person's backing for it, so the rule is established, and fails a check, unless
something recorded argues against it. With --suggest it also records the rule
the change implies, so the next use of the old wording is reported. A person's
change that reverses a rule in force contests the rule, so their own edit
never fails their build.

Every note is a suggestion. Checks report it, no check fails on it, and a
person decides about it with "kapi context review". Say where you saw it with
--seen-in and --quote. A note applies at the point its evidence comes from;
--point narrows that one axis at a time to a value inside it, such as
--point market=no, and --valid-from and --valid-to set the period in which it
applies. Take back a note of your own that was wrong with --withdraw <id>, in
the session that recorded it.`,
		Example: "  kapi context note \"the docs address the reader as you\"\n" +
			"  kapi context note --term Quickcast --instead-of \"Quick cast\" \\\n" +
			"    --seen-in README.md --quote \"Quickcast forecasts the next hour.\"\n" +
			"  kapi context note --from \"sign in\" --to \"log in\" --seen-in web/src/auth.tsx --suggest\n" +
			"  kapi context note --term \"Summer sale\" --instead-of \"Spring sale\" --seen-in promo/no.md \\\n" +
			"    --point market=no --valid-to 2026-09-01\n" +
			"  kapi context note --withdraw 0n794e2gk7 --why \"recorded the wrong way round\"",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectPath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			text := ""
			if len(args) == 1 {
				text = args[0]
			}
			term, _ := cmd.Flags().GetString("term")
			insteadOf, _ := cmd.Flags().GetStringArray("instead-of")
			from, _ := cmd.Flags().GetString("from")
			to, _ := cmd.Flags().GetString("to")
			withdraw, _ := cmd.Flags().GetString("withdraw")
			why, _ := cmd.Flags().GetString("why")
			seenIn, _ := cmd.Flags().GetStringSlice("seen-in")
			quote, _ := cmd.Flags().GetString("quote")
			suggest, _ := cmd.Flags().GetBool("suggest")
			advisory, _ := cmd.Flags().GetBool("advisory")
			points, _ := cmd.Flags().GetStringArray("point")
			validFrom, _ := cmd.Flags().GetString("valid-from")
			validTo, _ := cmd.Flags().GetString("valid-to")
			point, err := pointFrom(points)
			if err != nil {
				return err
			}

			switch {
			case withdraw != "":
				if text != "" || term != "" || from != "" || to != "" || len(point) > 0 || validFrom != "" || validTo != "" {
					return errors.New("--withdraw takes back an earlier note: record nothing else with it")
				}
				res, err := a.WithdrawContextOperation(cmd.Context(), host.ContextWithdrawRequest{
					Project: projectPath, ID: withdraw, Note: why,
				})
				if err != nil {
					return err
				}
				return output.Print(cmd, res)
			case from != "" || to != "":
				if from == "" || to == "" {
					return errors.New("a change needs both wordings: --from (what was there) and --to (what replaced it)")
				}
				if text != "" || term != "" {
					return errors.New("record a change with --from and --to alone; note what you noticed separately")
				}
				res, err := a.RecordContextCorrection(cmd.Context(), host.ContextCorrectRequest{
					Project:   projectPath,
					From:      from,
					To:        to,
					Evidence:  evidenceFrom(seenIn, quote),
					Suggest:   suggest,
					Advisory:  advisory,
					Note:      why,
					Point:     point,
					ValidFrom: validFrom,
					ValidTo:   validTo,
				})
				if err != nil {
					return err
				}
				return output.Print(cmd, a.WithAskedForms(cmd.Context(), projectPath, res))
			}
			if text == "" && term == "" {
				return errors.New("describe what you noticed, give the form the project uses with --term, or give --from and --to for a change")
			}
			if suggest || advisory {
				return errors.New("--suggest and --advisory go with a change (--from and --to); a note about a term is a suggestion already")
			}
			res, err := a.RecordContextObservation(cmd.Context(), host.ContextObserveRequest{
				Project:   projectPath,
				Text:      text,
				Term:      term,
				InsteadOf: insteadOf,
				Evidence:  evidenceFrom(seenIn, quote),
				Point:     point,
				ValidFrom: validFrom,
				ValidTo:   validTo,
			})
			if err != nil {
				return err
			}
			return output.Print(cmd, a.WithAskedForms(cmd.Context(), projectPath, res))
		},
	}
	cmd.Flags().String("term", "", "the form the project uses for a name or word")
	cmd.Flags().StringArray("instead-of", nil, "a form the project avoids for --term (repeatable)")
	cmd.Flags().String("from", "", "for a change a person made: the wording that was there")
	cmd.Flags().String("to", "", "for a change a person made: the wording that replaced it")
	cmd.Flags().Bool("suggest", false, "with --from and --to: also record the rule the change implies")
	cmd.Flags().Bool("advisory", false, "with --suggest: make that rule report without failing a check once kept")
	cmd.Flags().StringSlice("seen-in", nil, "a file you saw it in, or the change was made in (repeatable)")
	cmd.Flags().String("quote", "", "the wording you saw")
	cmd.Flags().StringArray("point", nil, "narrow where it applies, as axis=value within the point the evidence comes from, such as market=no (repeatable)")
	cmd.Flags().String("valid-from", "", "it applies from this date (2006-01-02) or instant on")
	cmd.Flags().String("valid-to", "", "it applies until this date (2006-01-02) or instant, not including it")
	cmd.Flags().String("withdraw", "", "take back a note of your own by its id")
	cmd.Flags().String("why", "", "what the person said about the change, or what was wrong with the note withdrawn")
	AddProjectFlag(cmd)
	return cmd
}

func newContextLogCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log [id]",
		Short: "List what was recorded, or what this session recorded",
		Long: `List what has been noted, imported and decided about this project's
context, newest first.

Each line has an id, when it happened, who did it, what it was about and its
status: suggested and waiting for a person, established and in force,
contested by another rule, or withdrawn, dropped or reset.

"--session this" is an assistant reading back what its own run recorded, which
is how it ends a task report. Narrow the list with --status to see what is
waiting for a decision, or with --session to see what one run did. Name one
id to see that rule or fact and every decision about it, the history Kapi
Desktop's Explore shows for it.

Text output lists the 50 most recent operations and counts the rest, unless
you set --limit. --all lists every operation; --json always includes
every operation.`,
		Example: "  kapi context log --session this\n" +
			"  kapi context log --status suggested\n" +
			"  kapi context log --session 0ab4e399 --json\n" +
			"  kapi context log --actor agent --since 2026-09-01\n" +
			"  kapi context log 0q7yfmxhj2",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectPath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			session, _ := cmd.Flags().GetString("session")
			status, _ := cmd.Flags().GetString("status")
			actor, _ := cmd.Flags().GetString("actor")
			since, _ := cmd.Flags().GetString("since")
			subjects, _ := cmd.Flags().GetBool("subjects")
			limit, _ := cmd.Flags().GetInt("limit")

			req := host.ContextLogRequest{
				Project:  projectPath,
				Session:  session,
				Status:   optypes.Status(status),
				Actor:    actor,
				Subjects: subjects,
				Limit:    limit,
			}
			if len(args) == 1 {
				req.ID = args[0]
			}
			if status != "" && !req.Status.Valid() {
				return fmt.Errorf("--status takes one of %v, not %q", optypes.Statuses, status)
			}
			if since != "" {
				at, perr := parseSince(since)
				if perr != nil {
					return perr
				}
				req.Since = at
			}
			res, err := a.ContextOperations(cmd.Context(), req)
			if err != nil {
				return err
			}
			// A --limit the caller chose is the length they asked to read.
			textLimit := output.TextLimit(cmd)
			if limit > 0 {
				textLimit = 0
			}
			return output.Print(cmd, res.WithTextLimit(textLimit))
		},
	}
	output.AddAllFlag(cmd.Flags())
	cmd.Flags().String("session", "", "only what one agent session recorded, or \"this\" for the session this run records under")
	cmd.Flags().String("status", "", "only operations at one status: suggested, established, contested, withdrawn, dropped or reset")
	cmd.Flags().String("actor", "", "only one actor, by name or by kind")
	cmd.Flags().String("since", "", "only what happened after a date (2006-01-02) or instant")
	cmd.Flags().Bool("subjects", false, "only what was recorded, leaving out the decisions about it")
	cmd.Flags().Int("limit", 0, "keep the most recent N (0 keeps them all)")
	AddProjectFlag(cmd)
	return cmd
}

func newContextResetCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reset --before <session | date | id>",
		Short: "Go back to how the context was at an earlier point",
		Long: `Go back to how this project's context was at an earlier point: before an
assistant's session started, before a date or a moment, or before one entry in
"kapi context log".

Everything recorded from that point on is set aside: it no longer applies, and
the project's terms, approved wording and voice are rebuilt as they were.
Nothing is erased. What was set aside stays in the log, and the reset is
recorded too, so a later reset to before it brings everything back.

To change your mind about one rule, decide again in "kapi context review"
instead. --dry-run lists what a reset would set aside without doing it.`,
		Example: "  kapi context reset --before s0ab4e399\n" +
			"  kapi context reset --before 2026-10-01 --dry-run\n" +
			"  kapi context reset --before 0n794e2gk7 --note \"back to before the import\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectPath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			before, _ := cmd.Flags().GetString("before")
			note, _ := cmd.Flags().GetString("note")
			req := host.ContextResetRequest{Project: projectPath, Before: before, Note: note}
			if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
				res, err := a.ContextResetScope(cmd.Context(), req)
				if err != nil {
					return err
				}
				return output.Print(cmd, res)
			}
			res, err := a.ResetContext(cmd.Context(), req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("before", "", "the point to go back to: an agent session, a date (2006-01-02) or instant, or an id from kapi context log")
	_ = cmd.MarkFlagRequired("before")
	cmd.Flags().Bool("dry-run", false, "list what the reset would set aside without recording it")
	cmd.Flags().String("note", "", "why")
	AddProjectFlag(cmd)
	return cmd
}

// evidenceFrom turns the --seen-in paths and the --quote into evidence. A quote
// with no path is evidence of wording nobody can find again, so it rides on the
// first path when there is one and stands alone when there is not.
func evidenceFrom(paths []string, quote string) []optypes.Evidence {
	if len(paths) == 0 {
		if quote == "" {
			return nil
		}
		return []optypes.Evidence{{Quote: quote}}
	}
	out := make([]optypes.Evidence, 0, len(paths))
	for i, path := range paths {
		e := optypes.Evidence{Path: path}
		if i == 0 {
			e.Quote = quote
		}
		out = append(out, e)
	}
	return out
}

// pointFrom reads the repeatable --point axis=value flags into a point.
func pointFrom(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(values))
	for _, v := range values {
		name, value, ok := strings.Cut(v, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("--point takes axis=value, such as --point market=no, not %q", v)
		}
		if held, twice := out[name]; twice && held != value {
			return nil, fmt.Errorf("--point sets %s twice (%s and %s): a note applies at one value per axis", name, held, value)
		}
		out[name] = value
	}
	return out, nil
}

// parseSince reads a --since value as a bare date or a full instant. A bare
// date is midnight UTC, the same reading a recipe's validity bounds take.
func parseSince(value string) (time.Time, error) {
	if at, err := time.Parse("2006-01-02", value); err == nil {
		return at, nil
	}
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since takes a date (2006-01-02) or an instant (2006-01-02T15:04:05Z), not %q", value)
	}
	return at, nil
}

// confirmAdvisory is the --advisory edit a decision asks for: nil when the flag
// was not given, so the rule keeps what it says.
func confirmAdvisory(cmd *cobra.Command) *bool {
	if !cmd.Flags().Changed("advisory") {
		return nil
	}
	v, _ := cmd.Flags().GetBool("advisory")
	return &v
}
