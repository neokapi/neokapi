package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/host"
)

// walkRules asks about each suggestion in turn and records each decision as it
// is made, so quitting part way keeps what was decided. It leaves the "since
// you last looked" marker where it is: the marker belongs to the review of
// what changed, and rules asks only about suggestions, which wait until they
// are decided.
func walkRules(cmd *cobra.Command, a *App, projectPath string, view *host.RulesDecideView, note string) error {
	w := cmd.OutOrStdout()
	in := bufio.NewReader(cmd.InOrStdin())
	var tally rulesTally
	for i, d := range view.Decisions {
		fmt.Fprintf(w, "\n[%d/%d] ", i+1, len(view.Decisions))
		if err := askRule(w, in, a, cmd, projectPath, view, d, note, &tally); err != nil {
			if errors.Is(err, errRulesQuit) {
				break
			}
			return err
		}
	}
	fmt.Fprintf(w, "\n%s\n", tally.line())
	return nil
}

// askRule asks one question until it is answered. Picking a number changes
// the option a keep takes and says again what keeping it does. A keep takes the
// other forms that are on the screen, and o leaves them out.
func askRule(w io.Writer, in *bufio.Reader, a *App, cmd *cobra.Command, projectPath string,
	view *host.RulesDecideView, d host.RuleDecision, note string, tally *rulesTally,
) error {
	chosen, other, also := d.Chosen, "", d.Offered(d.Chosen)
	if err := d.Write(w, chosen); err != nil {
		return err
	}
	options := len(d.Options)
	if d.Kind == host.RuleDecisionName {
		options++ // Other…
	}
	refused := ""
	if d.Voice != nil {
		refused = d.Voice.Refused
	}
	prompt := func() string {
		switch {
		case refused != "":
			return "n leave the voice as it is, l later, q quit"
		case d.Voice != nil:
			return "k accept, n leave the voice as it is, l later, q quit"
		}
		letters := "k keep, "
		if also != nil {
			letters += "o keep only this word, "
		}
		letters += "n not a rule, l later, "
		if options > 0 {
			letters += fmt.Sprintf("1-%d pick another, ", options)
		}
		return letters + "q quit"
	}
	record := func(req host.ContextReviewRequest) bool {
		req.Project, req.Note = projectPath, note
		res, err := a.DecideContextReview(cmd.Context(), req)
		if err != nil {
			fmt.Fprintf(w, "  not recorded: %v\n", err)
			return false
		}
		tally.kept += len(res.Kept)
		tally.dropped += len(res.Dropped)
		if res.Chosen != nil {
			tally.kept++
			tally.dropped += len(res.Chosen.SetAside)
		}
		return true
	}
	for {
		answer := ask(w, in, prompt())
		if answer == "o" && also != nil {
			record(d.KeepRequest(chosen, other, rulesview.FormAnswer{Exact: true}))
			return nil
		}
		switch answer {
		case "q", "":
			return errRulesQuit
		case "l":
			tally.later++
			return nil
		case "k":
			if refused != "" {
				fmt.Fprintln(w, "  "+refused)
				continue
			}
			forms := rulesview.FormAnswer{}
			if also != nil {
				forms.Forms = also.Forms
			}
			record(d.KeepRequest(chosen, other, forms))
			return nil
		case "n":
			record(d.DropRequest())
			return nil
		}
		n, err := strconv.Atoi(answer)
		switch {
		case err != nil || n < 1 || n > options:
			fmt.Fprintln(w, "  answer with one of the letters or numbers shown")
		case n <= len(d.Options):
			chosen, other, also = n-1, "", d.Offered(n-1)
			if err := host.WriteKept(w, d.Options[chosen].Consequence, also); err != nil {
				return err
			}
		default:
			form := askForm(w, in)
			if form == "" {
				continue
			}
			kept := view.Consequence(d, -1, form, nil)
			chosen, other, also = -1, form, kept.Also
			if err := host.WriteKept(w, kept.Consequence, also); err != nil {
				return err
			}
		}
	}
}

// askForm reads the form a person types for Other…, keeping its case.
func askForm(w io.Writer, in *bufio.Reader) string {
	fmt.Fprint(w, "Form to write: ")
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(w)
		return ""
	}
	return strings.TrimSpace(line)
}
