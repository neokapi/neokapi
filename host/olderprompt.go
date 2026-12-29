package host

import (
	"fmt"
	"maps"

	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// redraftFlag is the `kapi up` flag that says what the run does with stored
// AI translations made with an older prompt contract.
const redraftFlag = "redraft"

// olderPromptFlag reads --redraft. set is false when the flag was not given,
// which leaves the decision to the person at a terminal, or keeps.
func olderPromptFlag(cmd Command) (policy tool.OlderPrompt, set bool, err error) {
	f := cmd.Flags().Lookup(redraftFlag)
	if f == nil || !f.Changed {
		return "", false, nil
	}
	switch v := tool.OlderPrompt(f.Value.String()); v {
	case tool.OlderPromptKeep, tool.OlderPromptRedraft:
		return v, true, nil
	default:
		return "", false, fmt.Errorf("--redraft takes keep or redraft, got %q", f.Value.String())
	}
}

// applyOlderPrompt hands a translate step the run's older-prompt policy under
// tool.OlderPromptKey. A step handed none keeps, so only a policy to translate
// again is handed on. A machine translation engine has no prompt and drops it.
func (a *App) applyOlderPrompt(toolName string, config map[string]any) map[string]any {
	if a.olderPrompt != tool.OlderPromptRedraft || toolName != "translate" {
		return config
	}
	out := make(map[string]any, len(config)+1)
	maps.Copy(out, config)
	out[tool.OlderPromptKey] = a.olderPrompt
	return out
}

// decideOlderPrompt settles what the run does with the stored AI translations
// the plan found made with an older prompt, when --redraft did not say. A
// person at a terminal is asked; with nobody to ask (no terminal, or --yes)
// the run keeps them. Either way the count and the cost of translating them
// again have been printed in the plan line.
func (a *App) decideOlderPrompt(cmd Command, plan UpPlanOutput) error {
	n := plan.Totals.OlderPrompt
	if n == 0 || a.AssumeYes {
		return nil
	}
	isTTY := a.isTTY
	if isTTY == nil {
		isTTY = defaultIsStdinTTY
	}
	if !isTTY() {
		return nil
	}
	again, err := ConfirmDefaultNo(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(),
		fmt.Sprintf("Translate the %d AI translation(s) made with an older prompt again? [y/N] ", n))
	if err != nil {
		return err
	}
	if again {
		a.olderPrompt = tool.OlderPromptRedraft
	} else {
		a.olderPrompt = tool.OlderPromptKeep
	}
	return nil
}

// OlderPromptOutcome is what a run did with the stored AI translations made
// with an older prompt: Decision is "keep" or "redraft" (--redraft), and
// Tokens estimates what translating them again costs.
type OlderPromptOutcome struct {
	Count    int    `json:"count"`
	Tokens   int    `json:"tokens"`
	Decision string `json:"decision"`
}

// olderPromptOutcome reports the plan's stored AI translations made with an
// older prompt under the run's policy, or nil when there are none.
func (a *App) olderPromptOutcome(plan UpPlanOutput) *OlderPromptOutcome {
	t := plan.Totals
	if t.OlderPrompt == 0 {
		return nil
	}
	decision := tool.OlderPromptKeep
	if a.olderPrompt == tool.OlderPromptRedraft {
		decision = tool.OlderPromptRedraft
	}
	return &OlderPromptOutcome{Count: t.OlderPrompt, Tokens: t.OlderPromptTokens, Decision: string(decision)}
}

// planUnder is plan as it reads once the run's older-prompt policy is
// settled: translating them again moves the stored AI translations made with
// an older prompt from the stored count to the AI work, with their cost.
func planUnder(plan UpPlanOutput, policy tool.OlderPrompt) UpPlanOutput {
	if policy == tool.OlderPromptRedraft && plan.Redraft != string(policy) {
		t := &plan.Totals
		held := t.heldOlder.total()
		t.Drafts -= t.OlderPrompt - held - t.inFilesOlder
		t.InFiles -= t.inFilesOlder
		t.Unanswered += t.inFilesOlder
		t.Held -= held
		t.HeldUnlisted = min(t.HeldUnlisted, t.Held)
		t.ToTranslate += held + t.inFilesOlder
		t.inFilesOlder = 0
		t.held, t.heldOlder = t.held.without(t.heldOlder), unitKinds{}
		t.AIRemaining += t.OlderPrompt
		t.TokenEstimate += t.OlderPromptTokens
	}
	plan.Redraft = string(policy)
	return plan
}

// olderPromptNote is the plan line's account of stored AI translations made
// with an older prompt: how many, what the run does with them, and what
// translating them again costs. Empty when there are none.
func olderPromptNote(plan UpPlanOutput) string {
	t := plan.Totals
	if t.OlderPrompt == 0 {
		return ""
	}
	if plan.Redraft == string(tool.OlderPromptRedraft) {
		return fmt.Sprintf(" · %d AI translation(s) made with an older prompt, translated again", t.OlderPrompt)
	}
	cost := ""
	if plan.FlowCallsProvider {
		cost = fmt.Sprintf(" (≈%s tokens to translate again with --redraft=redraft)", compactTokens(t.OlderPromptTokens))
	}
	return fmt.Sprintf(" · %d AI translation(s) made with an older prompt, kept%s", t.OlderPrompt, cost)
}

// SetRedraftPolicy hands `kapi up` the project's redraft_on_contract_change
// policy, as a connected install reads it from its venue. never keeps the
// AI translations made with an older prompt without asking, always
// translates them again, and ask leaves the question to the person at a
// terminal. --redraft wins over it.
func (a *App) SetRedraftPolicy(p venue.RedraftPolicy) { a.redraftPolicy = p }

// RedraftPolicy is the policy SetRedraftPolicy set, empty when none was.
func (a *App) RedraftPolicy() venue.RedraftPolicy { return a.redraftPolicy }

// projectRedraft is the decision the project's policy makes, when it makes
// one: decided is false for ask and for no policy.
func (a *App) projectRedraft() (policy tool.OlderPrompt, decided bool) {
	switch a.redraftPolicy {
	case venue.RedraftNever:
		return tool.OlderPromptKeep, true
	case venue.RedraftAlways:
		return tool.OlderPromptRedraft, true
	}
	return "", false
}
