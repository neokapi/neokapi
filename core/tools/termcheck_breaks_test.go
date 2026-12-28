package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

func codeRun(typ, data string) model.Run {
	return model.PhR(model.PlaceholderRun{ID: "1", Type: typ, Data: data})
}

// A term beside a line break, a tab or a character reference is a use of the
// term, in the original and in the translation, and each range indexes the
// text of the block.
func TestTermCheck_ATermBesideABreak(t *testing.T) {
	t.Parallel()
	cfg := &tools.TermCheckConfig{
		TermRules:    []coreprofile.TermRule{{Term: "content memory", Replacement: "mémoire de contenu"}},
		SourceLocale: model.LocaleEnglish,
		TargetLocale: "fr",
	}
	br, tab, nbsp := codeRun("struct:break", "<br>"), codeRun("struct:tab", ""), codeRun("code:entity", "&nbsp;")
	beside := func(before string, code model.Run, after string) []model.Run {
		return []model.Run{model.TextR(before), code, model.TextR(after)}
	}
	cases := []struct {
		name           string
		source, target []model.Run
		wantErrs       int
	}{
		{"after a line break, missing", beside("New", br, "content memory"), beside("Nouveau", br, "stock"), 1},
		{"before a tab, missing", beside("The content memory", tab, "is new"), beside("Le stock", tab, "est nouveau"), 1},
		{"beside a reference, missing", beside("The", nbsp, "content memory"), beside("Le", nbsp, "stock"), 1},
		{"after a line break, there", beside("New", br, "content memory"), beside("Nouvelle", br, "mémoire de contenu"), 0},
		{"across a line break in both", beside("The content", br, "memory"), beside("La mémoire de", br, "contenu"), 0},
		{"a no-break space in the translation", beside("The content memory", br, "is new"), beside("La mémoire de", nbsp, "contenu"), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs, _ := tools.TermCheckRunViolations(cfg, tc.source, tc.target)
			assert.Len(t, errs, tc.wantErrs)
			assert.Len(t, tools.TermCheckRunMissed(cfg, tc.source, tc.target), tc.wantErrs)
		})
	}

	source, target := beside("New", br, "content memory"), beside("Nouvelle", br, "mémoire de contenu")
	overlays := tools.TermCheckOverlays(cfg, source, target)
	require.Len(t, overlays, 2)
	require.Len(t, overlays[0].Spans, 1)
	require.Len(t, overlays[1].Spans, 1)
	assert.Equal(t, "content memory", model.RunsText(overlays[0].Spans[0].Range.ExtractRuns(source)))
	assert.Equal(t, "mémoire de contenu", model.RunsText(overlays[1].Spans[0].Range.ExtractRuns(target)))
}

// A name to keep is looked for beside a line break too, and its position is
// the name in the text of the block.
func TestDNTCheck_ANameBesideABreak(t *testing.T) {
	t.Parallel()
	source := []model.Run{model.TextR("Open"), codeRun("struct:break", "<br>"), model.TextR("Acme Cloud")}
	run := func(target ...model.Run) []check.Finding {
		b := model.NewRunsBlock("b", source)
		b.SetTargetRuns("de", target)
		cfg := tools.NewDNTCheckConfig("de")
		cfg.Terms = []string{"Acme Cloud"}
		require.NoError(t, tools.NewDNTCheckTool(cfg).Annotate(tool.NewBlockView(b)))
		ann, ok := model.AnnoAs[*check.FindingsAnnotation](b, check.AnnotationKey)
		if !ok {
			return nil
		}
		return ann.Findings
	}
	found := run(model.TextR("Akme-Wolke öffnen"))
	require.Len(t, found, 1)
	assert.Equal(t, "Acme Cloud", found[0].OriginalText)
	assert.Equal(t, "Acme Cloud", model.RunsText(found[0].Position.ExtractRuns(source)))

	assert.Empty(t, run(model.TextR("Öffnen Sie Acme"), codeRun("struct:break", "<br>"), model.TextR("Cloud")))
}
