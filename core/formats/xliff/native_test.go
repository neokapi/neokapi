package xliff

import (
	"errors"
	"reflect"
	"testing"

	"github.com/neokapi/neokapi/core/model"
)

func TestParseNativeContent_BptEpt(t *testing.T) {
	src := `The quick brown <bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept> jumped.`
	nc := parseNativeContent(src)
	if got, want := len(nc.Inlines), 5; got != want {
		t.Fatalf("inline count: got %d want %d (%+v)", got, want, nc.Inlines)
	}
	if nc.Inlines[1].Bpt == nil {
		t.Fatalf("expected [1] to be Bpt, got %+v", nc.Inlines[1])
	}
	bpt := nc.Inlines[1].Bpt
	if got := AttrLookup(bpt.Attrs, "id"); got != "1" {
		t.Errorf("bpt id: got %q want %q", got, "1")
	}
	if got := AttrLookup(bpt.Attrs, "ctype"); got != "bold" {
		t.Errorf("bpt ctype: got %q want %q", got, "bold")
	}
	if len(bpt.Inner) != 1 || bpt.Inner[0].Text == nil {
		t.Fatalf("bpt inner: %+v", bpt.Inner)
	}
	if got, want := bpt.Inner[0].Text.Content, "<b>"; got != want {
		t.Errorf("bpt inner text: got %q want %q", got, want)
	}
	if nc.Inlines[3].Ept == nil {
		t.Fatalf("expected [3] to be Ept, got %+v", nc.Inlines[3])
	}
	if got, want := nc.Inlines[3].Ept.Inner[0].Text.Content, "</b>"; got != want {
		t.Errorf("ept inner text: got %q want %q", got, want)
	}
}

func TestRenderNativeVerbatim_Roundtrip(t *testing.T) {
	src := `The quick brown <bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept> jumped.`
	nc := parseNativeContent(src)
	got := renderNativeVerbatimOpts(parseNativeContent(src), renderOpts{})
	want := `The quick brown <bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept> jumped.`
	if got != want {
		t.Errorf("\ngot  %q\nwant %q", got, want)
	}
	// The same IR driven by the runs it was read as round-trips identically —
	// the two renderers agree whenever the model still says what the IR does.
	if got, err := renderNativeWithRuns(nc, nativeToRuns(nc)); err != nil || got != want {
		t.Errorf("\nrun-driven got  %q, %v\nwant %q", got, err, want)
	}
}

// #1477. The runs are the target's content and the IR is only its shape, so a
// text run a tool deleted must not come back from the IR. This is the shape
// `whitespace-correct --trim-trailing` produces on a target whose last run is a
// whitespace-only text node behind an inline code: the run is dropped outright,
// and the IR still has a node for it.
//
// Runs that hold other codes than the IR have no place in it. They are
// refused (errCodesDiffer), where the text was once dealt out to the IR's
// text nodes in order, around whatever code came next.
func TestRenderNativeWithRuns_DeletedRunsDoNotReturn(t *testing.T) {
	for _, tc := range []struct {
		name string
		ir   string
		runs []model.Run
		want string
		// refused says the runs hold other codes than the IR.
		refused bool
	}{
		{
			name: "trailing text run deleted behind an inline code",
			ir:   `Lagre  <g id="2">nå</g>   `,
			runs: []model.Run{
				{Text: &model.TextRun{Text: "Lagre  "}},
				{PcOpen: &model.PcOpenRun{ID: "2"}},
				{Text: &model.TextRun{Text: "nå"}},
				{PcClose: &model.PcCloseRun{ID: "2"}},
			},
			want: `Lagre  <g id="2">nå</g>`,
		},
		{
			name: "two text runs collapsed into one",
			ir:   `Lagre  <g id="2">nå</g> straks`,
			runs: []model.Run{
				{Text: &model.TextRun{Text: "Lagre nå straks"}},
			},
			refused: true,
		},
		{
			name:    "every run deleted, the codes with them",
			ir:      `  <g id="2"> </g>  `,
			runs:    nil,
			refused: true,
		},
		{
			name: "every text run deleted leaves the codes and no text",
			ir:   `  <g id="2"> </g>  `,
			runs: []model.Run{
				{PcOpen: &model.PcOpenRun{ID: "2"}},
				{PcClose: &model.PcCloseRun{ID: "2"}},
			},
			want: `<g id="2"></g>`,
		},
		{
			name: "a run added past the IR's shape still reaches the file",
			ir:   `Lagre <g id="2">nå</g>`,
			runs: []model.Run{
				{Text: &model.TextRun{Text: "Lagre "}},
				{PcOpen: &model.PcOpenRun{ID: "2"}},
				{Text: &model.TextRun{Text: "nå"}},
				{PcClose: &model.PcCloseRun{ID: "2"}},
				{Text: &model.TextRun{Text: " straks"}},
			},
			want: `Lagre <g id="2">nå</g> straks`,
		},
		{
			name: "opaque code content is never governed by the runs",
			ir:   `<bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept>`,
			runs: []model.Run{
				{PcOpen: &model.PcOpenRun{ID: "1"}},
				{Text: &model.TextRun{Text: "rev"}},
				{PcClose: &model.PcCloseRun{ID: "1"}},
			},
			want: `<bpt id="1" ctype="bold">&lt;b></bpt>rev<ept id="1">&lt;/b></ept>`,
		},
		{
			name:    "text with none of the IR's codes",
			ir:      `<bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept>`,
			runs:    []model.Run{{Text: &model.TextRun{Text: "rev"}}},
			refused: true,
		},
		{
			name: "a code moved",
			ir:   `Lagre <g id="2">nå</g><x id="3"/>`,
			runs: []model.Run{
				{Ph: &model.PlaceholderRun{ID: "3"}},
				{Text: &model.TextRun{Text: "Lagre "}},
				{PcOpen: &model.PcOpenRun{ID: "2"}},
				{Text: &model.TextRun{Text: "nå"}},
				{PcClose: &model.PcCloseRun{ID: "2"}},
			},
			refused: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderNativeWithRuns(parseNativeContent(tc.ir), tc.runs)
			if tc.refused {
				if !errors.Is(err, errCodesDiffer) || got != "" {
					t.Errorf("got %q, %v; want a refusal that writes nothing", got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("\ngot  %q, %v\nwant %q", got, err, tc.want)
			}
		})
	}
}

func TestParseNativeContent_Mrk(t *testing.T) {
	src := `<mrk mid="0" mtype="seg">Segment one.</mrk> <mrk mid="1" mtype="seg">Segment two.</mrk>`
	nc := parseNativeContent(src)
	if got, want := len(nc.Inlines), 3; got != want {
		t.Fatalf("inline count: got %d want %d", got, want)
	}
	if nc.Inlines[0].Mrk == nil || AttrLookup(nc.Inlines[0].Mrk.Attrs, "mid") != "0" || AttrLookup(nc.Inlines[0].Mrk.Attrs, "mtype") != "seg" {
		t.Errorf("[0] mrk: %+v", nc.Inlines[0].Mrk)
	}
	if nc.Inlines[1].Text == nil || nc.Inlines[1].Text.Content != " " {
		t.Errorf("[1] expected space text, got %+v", nc.Inlines[1])
	}
	if nc.Inlines[2].Mrk == nil || AttrLookup(nc.Inlines[2].Mrk.Attrs, "mid") != "1" {
		t.Errorf("[2] mrk: %+v", nc.Inlines[2].Mrk)
	}
}

func TestRenderBodyWithSegments_PreservesBetweenMrkText(t *testing.T) {
	src := `<mrk mid="0" mtype="seg">Segment one.</mrk> <mrk mid="1" mtype="seg">Segment two.</mrk>`
	nc := parseNativeContent(src)
	segs := []segView{
		{ID: "0", Runs: []model.Run{{Text: &model.TextRun{Text: "Segment one."}}}},
		{Ignorable: true, Runs: []model.Run{{Text: &model.TextRun{Text: " "}}}},
		{ID: "1", Runs: []model.Run{{Text: &model.TextRun{Text: "Segment two."}}}},
	}
	got, err := renderBodyWithSegments(nc, segs)
	want := `<mrk mid="0" mtype="seg">Segment one.</mrk> <mrk mid="1" mtype="seg">Segment two.</mrk>`
	if err != nil || got != want {
		t.Errorf("\ngot  %q, %v\nwant %q", got, err, want)
	}
	// Segments that come without the content between them would read back
	// with content they do not hold.
	if _, err := renderBodyWithSegments(nc, []segView{segs[0], segs[2]}); !errors.Is(err, errSegmentsDiffer) {
		t.Errorf("segments without the space between them: got %v, want errSegmentsDiffer", err)
	}
	// The space between them is written as it was read, and only as that.
	edited := []segView{segs[0], {Ignorable: true, Runs: []model.Run{{Text: &model.TextRun{Text: "  "}}}}, segs[2]}
	if _, err := renderBodyWithSegments(nc, edited); !errors.Is(err, errBetweenSegmentsEdited) {
		t.Errorf("an edited space between segments: got %v, want errBetweenSegmentsEdited", err)
	}
}

func TestRenderBodyWithSegments_PseudoSubstitution(t *testing.T) {
	// Native body has the original German text; segments carry pseudo'd
	// content. Body walker substitutes from runs while keeping bpt
	// attributes from native.
	src := `<bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept>`
	nc := parseNativeContent(src)
	segs := []segView{
		{ID: "s1", Runs: []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}},
			{Text: &model.TextRun{Text: "ƒõẋ"}}, // pseudo-translated
			{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		}},
	}
	got, err := renderBodyWithSegments(nc, segs)
	want := `<bpt id="1" ctype="bold">&lt;b></bpt>ƒõẋ<ept id="1">&lt;/b></ept>`
	if err != nil || got != want {
		t.Errorf("\ngot  %q, %v\nwant %q", got, err, want)
	}
}

// TestNativeToRuns_EquivalentToParseInlineContent proves the X1 perf fix
// is byte-neutral: deriving the generic Runs from the already-parsed
// native IR (nativeToRuns) yields exactly the same []model.Run that the
// old direct second-decoder path (parseInlineContent) produced. If this
// drifts, the reader would change its emitted Runs — so we lock it down
// across the full inline vocabulary.
func TestNativeToRuns_EquivalentToParseInlineContent(t *testing.T) {
	cases := []string{
		"",
		"plain text only",
		"leading <g id=\"1\">grouped</g> trailing",
		`The quick brown <bpt id="1" ctype="bold">&lt;b></bpt>fox<ept id="1">&lt;/b></ept> jumped.`,
		`<ph id="1">{0}</ph> and <x id="2" equiv-text="[X]"/> done`,
		`a<bx id="1" ctype="link"/>b<ex id="1"/>c`,
		`<it id="1" pos="open" ctype="bold">&lt;b></it>x<it id="2" pos="close">&lt;/b></it>`,
		`<it id="3" ctype="italic">&lt;i></it> standalone-it`,
		`<mrk mid="0" mtype="seg">Segment one.</mrk> <mrk mid="1" mtype="seg">Segment two.</mrk>`,
		`<mrk mtype="x-comment">noted</mrk> tail`,
		`pre <ph id="1">code<sub>nested<ph id="9">x</ph>still in sub</sub>more</ph> post`,
		`<ph id="1">a<sub>one</sub>b<sub>two</sub>c</ph>`,
		`<bpt id="1">open<sub>subtext</sub></bpt>mid<ept id="1">close</ept>`,
		`nested <g id="1"><g id="2">deep</g></g> end`,
		`text with <unknown attr="z">kept text</unknown> after`,
		`amp &amp; lt &lt; gt &gt; quote &quot; entities`,
		`&#x20AC; numeric ref and literal € euro`,
		`<ph id="1" ctype="x-custom" equiv-text="EQ">DATA</ph>`,
		`<g id="1" ctype="link" equiv-text="L">link text</g>`,
		`mixed <g id="1">a<ph id="2">P</ph>b<bpt id="3">&lt;b></bpt>c<ept id="3">&lt;/b></ept>d</g> tail`,
	}
	for _, src := range cases {
		want := parseInlineContent(src)
		got := nativeToRuns(parseNativeContent(src))
		if !reflect.DeepEqual(want, got) {
			t.Errorf("nativeToRuns mismatch for %q:\nwant %#v\ngot  %#v", src, want, got)
		}
	}
}

// A code that stands alone carries its sub-flow text with it: the reader
// gives that text as the run after the code, and a move of the code moves it.
func TestWriteFromRuns_ACodeMovesWithItsSubFlow(t *testing.T) {
	nc := parseNativeContent(`A <ph id="1">code<sub>tip</sub></ph> B<x id="2"/>`)
	read := nativeToRuns(nc)
	if got, want := model.RunsEditText(read), `A <x id="1/"/>tip B<x id="2/"/>`; got != want {
		t.Fatalf("read %q, want %q", got, want)
	}
	// [text, ph 1, sub text, text, x 2] with x 2 moved to the front.
	moved := []model.Run{read[4], read[0], read[1], read[2], read[3]}
	got, err := renderNativeWithRunsOpts(nc, moved, renderOpts{}, true)
	want := `<x id="2"/>A <ph id="1">code<sub>tip</sub></ph> B`
	if err != nil || got != want {
		t.Errorf("\ngot  %q, %v\nwant %q", got, err, want)
	}
	if back := nativeToRuns(parseNativeContent(got)); model.RunsEditText(back) != model.RunsEditText(moved) {
		t.Errorf("reads back %q, given %q", model.RunsEditText(back), model.RunsEditText(moved))
	}
	// Without leave to write from the runs, the move is refused.
	if _, err := renderNativeWithRunsOpts(nc, moved, renderOpts{}, false); !errors.Is(err, errCodesDiffer) {
		t.Errorf("got %v, want errCodesDiffer", err)
	}
}
