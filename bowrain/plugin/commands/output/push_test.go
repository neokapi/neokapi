package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
)

// TestPushOutput_FormatRecipeGovernance: a written governance write names
// the write and who it takes effect for, a dry run says what it would send,
// and a recipe behind the server names the server's write.
func TestPushOutput_FormatRecipeGovernance(t *testing.T) {
	for _, tc := range []struct {
		g    RecipeGovernance
		want string
	}{
		{RecipeGovernance{State: "written", Write: "0vgg0vbexnmgk32r65p0eeg9"}, "Sent the governance and project settings in kapi.yaml (write "},
		{RecipeGovernance{State: "written", DryRun: true}, "Would send the governance and project settings in kapi.yaml.\n"},
		{RecipeGovernance{State: "written", Replaced: []string{"a", "b", "c", "d", "e", "f"}}, "They replace on the server: a, b, c, d, e, and 1 more.\n"},
		{RecipeGovernance{State: "written", DryRun: true, Replaced: []string{`name (the server has "x")`}}, `They would replace on the server: name (the server has "x").`},
		{RecipeGovernance{State: "behind", Head: "0vgg0vbexnmgk32r65p0eeg9"}, "`kapi push --replace-settings` sends yours in their place"},
		{RecipeGovernance{State: "behind", Head: "0vgg0vbexnmgk32r65p0eeg9", MissingCommit: "0123456789abcdef0123456789abcdef01234567"}, "come from commit 0123456789ab, which this clone does not have"},
		{RecipeGovernance{State: "agreed"}, ""},
	} {
		var b bytes.Buffer
		g := tc.g
		PushOutput{RecipeGovernance: &g}.FormatRecipeGovernance(&b)
		if tc.want == "" {
			if b.Len() != 0 {
				t.Errorf("%s: want nothing, got %q", tc.g.State, b.String())
			}
			continue
		}
		if !strings.Contains(b.String(), tc.want) {
			t.Errorf("missing %q in %q", tc.want, b.String())
		}
	}
}

func TestPushOutput_FormatText_LoopFooter(t *testing.T) {
	tests := []struct {
		name     string
		out      PushOutput
		contains []string
		absent   []string
	}{
		{
			name: "on-push footer with web destinations",
			out: PushOutput{
				BlocksPushed:   12,
				BlocksUploaded: 12,
				WordCount:      240,
				FilesScanned:   3,
				Converge:       "on-push",
				ProjectURL:     "https://bowrain.example.com/acme/p/proj123/s/main",
				ReviewURL:      "https://bowrain.example.com/acme/review",
			},
			contains: []string{
				"Pushed 12 blocks (12 uploaded), 240 words (scanned 3 files)",
				"The server now translates and checks what you pushed. What needs a person waits in Review",
				"Project: https://bowrain.example.com/acme/p/proj123/s/main",
				"Review:  https://bowrain.example.com/acme/review",
			},
		},
		{
			name: "manual policy points at kapi up",
			out: PushOutput{
				BlocksPushed: 1,
				Converge:     "manual",
				ProjectURL:   "https://bowrain.example.com/acme/p/proj123/s/main",
			},
			contains: []string{
				"The server waits. Run 'kapi up', or start a run in the web app, to translate what you pushed",
				"Project: https://bowrain.example.com/acme/p/proj123/s/main",
			},
			absent: []string{"Review:"},
		},
		{
			name: "dry run stays footer-free",
			out: PushOutput{
				BlocksPushed: 12,
				DryRun:       true,
				Converge:     "on-push",
				ProjectURL:   "https://bowrain.example.com/acme/p/proj123/s/main",
			},
			contains: []string{"Would push 12 blocks"},
			absent:   []string{"The server", "Project:"},
		},
		{
			name: "no-op push stays footer-free",
			out: PushOutput{
				UpToDate:   true,
				Converge:   "on-push",
				ProjectURL: "https://bowrain.example.com/acme/p/proj123/s/main",
			},
			contains: []string{"Already up to date."},
			absent:   []string{"The server", "Project:"},
		},
		{
			name:     "no server coordinates, no footer",
			out:      PushOutput{BlocksPushed: 2, WordCount: 4, FilesScanned: 1},
			contains: []string{"Pushed 2 blocks"},
			absent:   []string{"The server", "Project:", "Review:"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tt.out.FormatText(&buf); err != nil {
				t.Fatalf("FormatText: %v", err)
			}
			got := buf.String()
			for _, want := range tt.contains {
				if !strings.Contains(got, want) {
					t.Errorf("output missing %q\n---\n%s", want, got)
				}
			}
			for _, not := range tt.absent {
				if strings.Contains(got, not) {
					t.Errorf("output unexpectedly contains %q\n---\n%s", not, got)
				}
			}
		})
	}
}

func TestPushOutput_FormatText_VoiceLine(t *testing.T) {
	tests := []struct {
		name     string
		out      PushOutput
		contains []string
		absent   []string
	}{
		{
			name: "carried with the push",
			out: PushOutput{
				BlocksPushed: 3,
				VoiceProfile: "Acme Voice",
				VoiceAction:  "carried",
			},
			contains: []string{`Voice profile: "Acme Voice" is in the workspace as this project has it`},
		},
		{
			name: "carried on a push that moved no content",
			out: PushOutput{
				UpToDate:     true,
				VoiceProfile: "Acme Voice",
				VoiceAction:  "carried",
			},
			contains: []string{`Voice profile: "Acme Voice" is in the workspace as this project has it`},
		},
		{
			name: "a profile the workspace holds is left there",
			out: PushOutput{
				BlocksPushed: 1,
				VoiceProfile: "Acme Voice",
				VoiceAction:  "left",
			},
			contains: []string{`Voice profile: "Acme Voice" lives in Bowrain, and this push left it as it is there. Edit it in Bowrain`},
			absent:   []string{"brand hub"},
		},
		{
			name: "skipped carries the reason",
			out: PushOutput{
				BlocksPushed: 1,
				VoiceProfile: "Acme Voice",
				VoiceAction:  "skipped",
				VoiceReason:  "--no-brand",
			},
			contains: []string{`Voice profile: "Acme Voice" not pushed (--no-brand)`},
		},
		{
			name: "dry run announces the would-push",
			out: PushOutput{
				DryRun:       true,
				BlocksPushed: 3,
				VoiceProfile: "Acme Voice",
				VoiceAction:  "would-push",
			},
			contains: []string{`Would send voice profile "Acme Voice" to the workspace`},
			absent:   []string{"Voice profile:"},
		},
		{
			name:     "no brand push, no line",
			out:      PushOutput{BlocksPushed: 2},
			absent:   []string{"Voice profile"},
			contains: []string{"Pushed 2 blocks"},
		},
		{
			// A recipe edit that stops declaring a collection must say what
			// became of it. Silence here reads as "removed", which is the one
			// thing that did not happen.
			name: "an undeclared collection is reported as kept",
			out: PushOutput{
				BlocksPushed:          1,
				UndeclaredCollections: []string{"marketing", "legacy"},
			},
			contains: []string{
				"no longer declares (kept, with their content): marketing, legacy",
			},
		},
		{
			// A governed term the push changed waits for review: the report
			// names the term, the change-set it waits in and where to review
			// it, even when the push proposed no operation of its own.
			name: "terms that wait name their change-set",
			out: PushOutput{
				BlocksPushed: 1,
				TermsWaiting: []string{"banword", "otherword"},
				ChangesetID:  "cs-9",
				ChangesetURL: "https://bowrain.cloud/acme/context/changes/cs-9",
			},
			contains: []string{
				"Terms: 2 terms wait for review in change-set cs-9: banword, otherword",
				"Review it at https://bowrain.cloud/acme/context/changes/cs-9",
			},
			absent: []string{"governed edit(s)"},
		},
		{
			name:     "one term that waits",
			out:      PushOutput{BlocksPushed: 1, TermsWaiting: []string{"banword"}, ChangesetID: "cs-9"},
			contains: []string{"Terms: 1 term waits for review in change-set cs-9: banword"},
		},
		{
			// The part that carries the context log can be empty: a term the
			// terms part sent is named too.
			name: "edits saved as suggestions, and the term that is why",
			out: PushOutput{
				BlocksPushed: 1, ConceptsApplied: 2, TermsSuggested: 1,
				Context: &connector.ContextExchange{OutsideRegion: []string{"boat"}},
			},
			contains: []string{
				"Terms: applied 2 concept edit(s) and 0 relation edit(s) directly",
				"Terms: saved 1 edit(s) as suggestions. A reviewer decides them",
				"1 term is outside the region you manage: boat.",
			},
		},
		{
			name: "a term that nobody else could approve",
			out: PushOutput{
				BlocksPushed: 1, ContextObjects: 1, ContextOperations: 2,
				Context: &connector.ContextExchange{InEffect: []string{"boat"}},
			},
			contains: []string{
				"Context: stored 2 recorded operation(s) in 1 object(s)\nIn effect: boat. You own the workspace",
			},
			absent: []string{"waits for review"},
		},
		{
			name:   "nothing undeclared, no line",
			out:    PushOutput{BlocksPushed: 1},
			absent: []string{"no longer declares"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tt.out.FormatText(&buf); err != nil {
				t.Fatalf("FormatText: %v", err)
			}
			got := buf.String()
			for _, want := range tt.contains {
				if !strings.Contains(got, want) {
					t.Errorf("output missing %q\n---\n%s", want, got)
				}
			}
			for _, not := range tt.absent {
				if strings.Contains(got, not) {
					t.Errorf("output unexpectedly contains %q\n---\n%s", not, got)
				}
			}
		})
	}
}

// The push footer says what the platform did not accept. A refused approval
// still stored its content, so a silent report reads as "approved" to the one
// person in a position to notice otherwise.
func TestPushOutput_FormatText_RefusedVerdicts(t *testing.T) {
	tests := []struct {
		name     string
		out      PushOutput
		contains []string
		absent   []string
	}{
		{
			name: "one line per language and reason, in the plain register",
			out: PushOutput{
				BlocksPushed: 47,
				VerdictsRefused: []venue.DecisionRefusal{
					{Locale: "fr-FR", Kind: venue.VerdictApproval, Reason: venue.RefusedNoReviewPermission, Count: 2},
					{Locale: "de-DE", Kind: venue.VerdictApproval, Reason: venue.RefusedSeparationOfDuties, Count: 1},
					{Locale: "nb-NO", Kind: venue.VerdictDemotion, Reason: venue.RefusedEstablishedWithdrawal, Count: 2},
				},
				VerdictsRetired: 5,
			},
			contains: []string{
				"2 approvals not accepted for fr-FR: no review permission",
				"1 approval not accepted for de-DE: separation of duties",
				"2 demotions not accepted for nb-NO: withdrawing an approved translation needs review permission",
				"5 local record(s) now match the platform; they will not be sent again",
			},
		},
		{
			name: "source approvals sent to a reviewer are counted, not refused",
			out: PushOutput{
				BlocksPushed:            3,
				SourceApprovalsProposed: []venue.ProposedApprovals{{Locale: "en", Count: 1}},
			},
			contains: []string{"1 source approval sent for review"},
			absent:   []string{"not accepted"},
		},
		{
			name: "a rejection the platform put on one more text",
			out: PushOutput{BlocksPushed: 3, RejectionsRepeated: []venue.RepeatedRejections{
				{ItemName: "guide.md", Variant: "nb", Count: 1}, {ItemName: "guide.md", Variant: "de", Count: 2}}},
			contains: []string{
				"1 rejection in guide.md (nb) also applies to another block with the same words",
				"2 rejections in guide.md (de) also apply to other blocks with the same words",
			},
			absent: []string{"not accepted"},
		},
		{
			name: "a push the platform accepted whole says nothing about it",
			out:  PushOutput{BlocksPushed: 47},
			absent: []string{
				"not accepted",
				"now match the platform",
				"sent for review",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tt.out.FormatText(&buf); err != nil {
				t.Fatalf("FormatText: %v", err)
			}
			got := buf.String()
			for _, want := range tt.contains {
				if !strings.Contains(got, want) {
					t.Errorf("output missing %q\ngot:\n%s", want, got)
				}
			}
			for _, unwanted := range tt.absent {
				if strings.Contains(got, unwanted) {
					t.Errorf("output should not contain %q\ngot:\n%s", unwanted, got)
				}
			}
		})
	}
}

// A push that the server has not confirmed says so with its id, and one that
// landed says nothing of it. The JSON carries the state and the id of both.
func TestPushOutput_SaysWhenAPushIsNotKnownToHaveLanded(t *testing.T) {
	for state, want := range map[string]string{
		"applied": "",
		"queued":  "The server is still applying push p1, and kapi has stopped waiting for it. `kapi status` shows what became of it",
		"unknown": "The server took push p1, and kapi could not check whether it has been applied. Run `kapi status` to check again",
	} {
		out := PushOutput{Ingest: state, PushID: "p1", BlocksPushed: 1}
		var b bytes.Buffer
		if err := out.FormatText(&b); err != nil {
			t.Fatal(err)
		}
		if want == "" && strings.Contains(b.String(), "p1") || !strings.Contains(b.String(), want) {
			t.Errorf("%s: %q", state, b.String())
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(raw); !strings.Contains(got, `"ingest":"`+state+`"`) || !strings.Contains(got, `"push_id":"p1"`) {
			t.Errorf("%s: %s", state, got)
		}
	}
}

// The push report names the files that left and came back, and says what it
// left alone. The line is bounded, and the JSON output lists every file.
func TestPushOutput_FormatItems(t *testing.T) {
	names := []string{"a.md", "b.md", "c.md", "d.md"}
	for _, tc := range []struct {
		name string
		out  PushOutput
		want string
	}{
		{"applied", PushOutput{Ingest: "applied", RetiredItems: names},
			"Retired 4 files whose source is gone: a.md, b.md, c.md and 1 more\n"},
		{"not yet applied", PushOutput{Ingest: "queued", RetiredItems: names[:1]},
			"Retiring 1 file whose source is gone: a.md\n"},
		{"dry run", PushOutput{DryRun: true, RetiredItems: names[:2]},
			"Would retire 2 files whose source is gone: a.md, b.md\n"},
		{"returned", PushOutput{ReturnedItems: names[:1]},
			"Brought back 1 file with its translations: a.md\n"},
		{"kept", PushOutput{KeptItems: names[:1]},
			"Kept 1 file on the server that this checkout does not have: a.md\n"},
		{"outside", PushOutput{OutsideRecipe: &venue.PushOutside{Count: 30, Items: names}},
			"Left 30 files on the server that no pattern in kapi.yaml matches: a.md, b.md, c.md and 27 more\n"},
	} {
		var b bytes.Buffer
		tc.out.FormatItems(&b)
		if !strings.Contains(b.String(), tc.want) {
			t.Errorf("%s: missing %q in %q", tc.name, tc.want, b.String())
		}
	}
	var b bytes.Buffer
	PushOutput{}.FormatItems(&b)
	if b.Len() != 0 {
		t.Errorf("nothing to say, got %q", b.String())
	}
}
