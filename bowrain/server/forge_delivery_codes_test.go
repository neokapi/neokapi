package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
)

// The branch can hold other links and images than the text a translation was
// made for while its words are the same. The delivered translation leads where
// the file on the branch leads.
func TestDelivery_ATranslationHasTheLinksOfTheFile(t *testing.T) {
	for _, tc := range []struct {
		name         string
		source, path string
		body         string
		fr           map[string][]string
		changed      *strings.Replacer
		want         string
	}{
		{
			name:   "Markdown",
			source: "guide.md", path: "guide.fr.md",
			body: "Read [the guide](https://acme.test/v1) first.\n\nSee ![a chart](/img/old.png) here.\n",
			fr: map[string][]string{
				"Read the guide first.": {"Lisez |le guide| d'abord."}, "See a chart here.": {"Voyez |un schéma| ici."},
			},
			changed: strings.NewReplacer("/v1", "/v2", "old.png", "new.png"),
			want:    "Lisez [le guide](https://acme.test/v2) d'abord.\n\nVoyez ![un schéma](/img/new.png) ici.\n",
		},
		{
			name:   "HTML",
			source: "page.html", path: "page.fr.html",
			body: `<p>Read <a class="x" href="/v1">the guide</a> first.</p>` + "\n",
			fr: map[string][]string{
				"Read the guide first.": {"Lisez |le guide| d'abord."},
			},
			changed: strings.NewReplacer(`class="x" href="/v1"`, `href="/v2" class="y"`),
			want:    `<p>Lisez <a href="/v2" class="y">le guide</a> d'abord.</p>` + "\n",
		},
		{
			// Each occurrence has a translation of its own, and nothing in the
			// words says that they changed places.
			name:   "the same sentence twice, in the other order",
			source: "list.md", path: "list.fr.md",
			body: "* Read [the guide](/start)\n* Read [the guide](/deploy)\n",
			fr: map[string][]string{
				"Read the guide": {"Lisez |le guide", "Lisez |le guide"},
			},
			changed: strings.NewReplacer("/start", "/deploy", "/deploy", "/start"),
			want:    "* Lisez [le guide](/deploy)\n* Lisez [le guide](/start)\n",
		},
		{
			// The same number of codes and other ones: the words around a code
			// depend on what it is.
			name:   "other codes",
			source: "guide.md", path: "guide.fr.md",
			body: "Press **Start** to begin.\n\nSave often\n",
			fr: map[string][]string{
				"Press Start to begin.": {"Appuyez sur |Démarrer| pour commencer."}, "Save often": {"Enregistrez souvent"},
			},
			changed: strings.NewReplacer("**Start**", "[Start](/start)"),
			want:    "Press [Start](/start) to begin.\n\nEnregistrez souvent\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDeliveryProject(t, "site")
			p.write(t, "site", tc.source, tc.body)
			p.fetch(t, "site")
			p.translate(t, tc.source, tc.fr)
			branch := tc.changed.Replace(tc.body)
			require.NotEqual(t, tc.body, branch)
			p.write(t, "site", tc.source, branch)

			p.deliver(t)
			assert.Equal(t, tc.want, p.read(t, "site", tc.path))
		})
	}
}

// A Word file names the address of a link by a number of its own. The number a
// translation was drafted with can be another link's by the time it is
// delivered.
func TestDelivery_AWordLinkKeepsItsNumber(t *testing.T) {
	const guide, terms = "https://acme.test/guide", "https://acme.test/terms"
	sentence := func(id string) string {
		return `<w:p>` + wordRun("Read ") + wordHyperlink(id, "the guide") + wordRun(" first.") + `</w:p>`
	}
	p := newDeliveryProject(t, "site")
	p.write(t, "site", "guide.docx", wordFile(t, []string{guide}, sentence("rId1")))
	p.fetch(t, "site")
	p.translate(t, "guide.docx", map[string][]string{"Read the guide first.": {"Lisez |le guide| d'abord."}})
	p.write(t, "site", "guide.docx", wordFile(t, []string{terms, guide},
		`<w:p>`+wordHyperlink("rId1", "Terms")+`</w:p>`+sentence("rId2")))

	p.deliver(t)
	body, leads := readWordFile(t, filepath.Join(p.repos["site"], "guide.fr.docx"))
	assert.Contains(t, body, "le guide", "the words are delivered")
	var to []string
	for _, id := range regexp.MustCompile(`<w:hyperlink [^>]*r:id="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		to = append(to, leads[id[1]])
	}
	assert.Equal(t, []string{terms, guide}, to)
}

// deliveryProjectWithRuns is a project with one repository, "site", over
// PostgreSQL, with the run loop and the translation worker.
func deliveryProjectWithRuns(t *testing.T) (*outageHarness, deliveryProject) {
	t.Helper()
	h := newOutageHarness(t)
	h.s.ConnectorReg = platconn.NewRegistry()
	h.s.ConnectorConfigStore = bstore.NewConnectorConfigStore(h.db.DB, nil)
	h.s.Services = service.NewServices(h.cs, h.s.ConnectorReg, registry.NewFormatRegistry(), registry.NewToolRegistry())
	return h, deliveryProjectOn(t, h.s, "site")
}

// Where the file holds the codes the translation was made with, it is
// delivered as it was approved: with an address chosen for the language, and
// without a code somebody took out. PostgreSQL gives the codes back as they
// were read.
func TestDelivery_AnApprovedTranslationIsDeliveredAsItIs(t *testing.T) {
	_, p := deliveryProjectWithRuns(t)
	p.write(t, "site", "guide.md", "Read [the guide](/en) first.\n\nPress **Start** now.\n")
	p.fetch(t, "site")
	rows := p.texts(t, "guide.md")
	require.Len(t, rows, 2)
	rows[0].Block.SetTargetRuns("fr", leadingTo(t, rows[0].Block.SourceRuns(), "/fr?a=1&b=2"))
	rows[1].Block.SetTargetRuns("fr", []model.Run{model.TextR("Démarrez")})
	require.NoError(t, p.ContentStore.StoreBlocks(t.Context(), "proj1", "main", []*model.Block{rows[0].Block, rows[1].Block}))

	p.deliver(t)
	assert.Equal(t, "Read [the guide](/fr?a=1&b=2) first.\n\nDémarrez\n", p.read(t, "site", "guide.fr.md"))
}

// An approval ends when a link of the text changes. Given again before there is
// a new draft, it is one of the words: the translation still has the earlier
// link, which nobody chose for the language, and gets the present one. An
// address of its own was chosen, and so was a link somebody took out.
func TestDelivery_AnApprovalGivenAgainAfterTheLinksChanged(t *testing.T) {
	_, p := deliveryProjectWithRuns(t)
	proj, err := p.ContentStore.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	proj.Properties = map[string]string{"workflow_enabled": "true"}
	require.NoError(t, p.ContentStore.UpdateProject(t.Context(), proj))
	ledger, ok := platstore.Capability[platstore.DecisionStore](p.ContentStore)
	require.True(t, ok)
	approve := func(at string) {
		var decisions []venue.UnitDecision
		for _, row := range p.texts(t, "guide.md") {
			decisions = append(decisions, venue.UnitDecision{
				ItemName: "guide.md", Unit: row.SourceID, Variant: "fr", Basis: row.SourceRevision,
				Revision: model.RunsRevision(model.Variant("fr"), row.Block.TargetRuns("fr")),
				Status:   string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
				DecidedBy: "reviewer-1", Updated: at,
			})
		}
		_, err := ledger.UpsertUnitDecisions(t.Context(), "proj1", "main", decisions)
		require.NoError(t, err)
	}

	const text = "Read [the guide](/guide) first.\n\nSee [the terms](/terms) too.\n\nPress [Start](/start) now.\n"
	p.write(t, "site", "guide.md", text)
	p.fetch(t, "site")
	p.translate(t, "guide.md", map[string][]string{
		"Read the guide first.": {"Lisez |le guide| d'abord."}, "See the terms too.": {"Voyez |les conditions| aussi."},
		"Press Start now.": {"Appuyez sur |Démarrer| maintenant."},
	})
	rows := p.texts(t, "guide.md")
	require.Len(t, rows, 3)
	rows[1].Block.SetTargetRuns("fr", leadingTo(t, rows[1].Block.TargetRuns("fr"), "/fr/conditions"))
	rows[2].Block.SetTargetRuns("fr", []model.Run{model.TextR("Démarrez maintenant.")})
	require.NoError(t, p.ContentStore.StoreBlocks(t.Context(), "proj1", "main", []*model.Block{rows[1].Block, rows[2].Block}))
	approve("2026-01-01T00:00:00Z")
	p.deliver(t)
	const approved = "Lisez [le guide](/guide) d'abord.\n\nVoyez [les conditions](/fr/conditions) aussi.\n\nDémarrez maintenant.\n"
	require.Equal(t, approved, p.read(t, "site", "guide.fr.md"))

	p.write(t, "site", "guide.md", strings.NewReplacer("/guide", "/v2/guide", "/terms", "/v2/terms", "/start", "/v2/start").Replace(text))
	p.fetch(t, "site")
	for _, row := range p.texts(t, "guide.md") {
		require.False(t, targetApproved(row.Block, "fr"), "the approval of %q ended with its link", row.Block.SourceText())
	}
	approve("2026-01-02T00:00:00Z")
	p.deliver(t)
	assert.Equal(t, strings.Replace(approved, "/guide", "/v2/guide", 1), p.read(t, "site", "guide.fr.md"))
}

// A translation somebody wrote in a file records no text it was made for, and
// its approval names one. When only a link of that text changed, the
// translation gets the new link. When its words did, the text stays in the
// language of the document.
func TestDelivery_TheApprovalNamesTheTextOfATranslation(t *testing.T) {
	h, p := deliveryProjectWithRuns(t)
	p.write(t, "site", "guide.md", "Read [the guide](/guide) first.\n\nSave often.\n\nPay now.\n")
	p.fetch(t, "site")
	p.translate(t, "guide.md", map[string][]string{
		"Read the guide first.": {"Lisez |le guide| d'abord."}, "Save often.": {"Enregistrez."}, "Pay now.": {"Payez."},
	})
	var blocks []*model.Block
	var decisions []venue.UnitDecision
	fr := model.Variant("fr")
	for _, row := range p.texts(t, "guide.md") {
		require.True(t, row.Block.SetDerivation(fr, nil))
		blocks = append(blocks, row.Block)
		decisions = append(decisions, venue.UnitDecision{
			ItemName: "guide.md", Unit: row.SourceID, Variant: "fr", Basis: row.SourceRevision, Revision: model.RunsRevision(fr, row.Block.TargetRuns("fr")),
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved, DecidedBy: "reviewer-1", Updated: "2026-01-01T00:00:00Z",
		})
	}
	require.NoError(t, p.ContentStore.StoreBlocks(t.Context(), "proj1", "main", blocks))
	ledger, ok := platstore.Capability[platstore.DecisionStore](p.ContentStore)
	require.True(t, ok)
	_, err := ledger.UpsertUnitDecisions(t.Context(), "proj1", "main", decisions)
	require.NoError(t, err)

	p.write(t, "site", "guide.md", "Read [the guide](/v2/guide) first.\n\nSave now and then.\n\nPay now.\n")
	p.fetch(t, "site")
	p.deliver(t)
	assert.Equal(t, "Lisez [le guide](/v2/guide) d'abord.\n\nSave now and then.\n\nPayez.\n", p.read(t, "site", "guide.fr.md"))
	assert.Equal(t, map[string]bool{"Lisez le guide d'abord.": true, "Payez.": true}, shippedInFrench(t, h.s, "false"))

	// Nobody approved these wordings, so nothing says which text they were made
	// for. The approval of the text's earlier translation is not about them, also
	// where it names another text than the present one.
	for i, wording := range map[int]string{1: "Enregistrez de temps en temps.", 2: "Réglez."} {
		b := p.texts(t, "guide.md")[i].Block
		b.SetTargetText("fr", wording)
		b.SetEditionStatus(fr, model.Status(model.TargetStatusTranslated))
		b.SetDerivation(fr, nil)
		require.NoError(t, p.ContentStore.StoreBlocks(t.Context(), "proj1", "main", []*model.Block{b}))
	}
	assert.Equal(t, map[string]bool{
		"Lisez le guide d'abord.": true, "Enregistrez de temps en temps.": false, "Réglez.": false,
	}, shippedInFrench(t, h.s, "false"))
}

// leadingTo is a Markdown text with one link, leading to address.
func leadingTo(t *testing.T, runs []model.Run, address string) []model.Run {
	t.Helper()
	runs = model.CloneRuns(runs)
	require.Len(t, runs, 5)
	require.NotNil(t, runs[1].PcOpen)
	require.NotNil(t, runs[3].PcClose)
	was := runs[1].PcOpen.Attrs[model.AttrHref]
	require.Contains(t, runs[3].PcClose.Data, was)
	runs[1].PcOpen.Attrs = map[string]string{model.AttrHref: address}
	runs[3].PcClose.Data = strings.Replace(runs[3].PcClose.Data, was, address, 1)
	return runs
}

// A model's reply that lost a code of the text, or holds one twice, is no
// draft: the run asks once more and then leaves the text with what it had. A
// text whose link alone changed had its translation, which is delivered with
// the new link. A new text and a changed one stay in the language of the
// document, whatever translation the project still keeps in their place.
func TestDelivery_AfterARunWhoseDraftsHadOtherCodes(t *testing.T) {
	// A tag in a reply to one text, or in the JSON of a reply to several.
	tag := regexp.MustCompile(`(?:<|\\u003c)x id=\\?"\w+\\?"/(?:>|\\u003e)`)
	for name, spoil := range map[string]func(tag string) string{
		"lost":  func(string) string { return "" },
		"twice": func(tag string) string { return tag + tag },
	} {
		t.Run(name, func(t *testing.T) {
			h, p := deliveryProjectWithRuns(t)
			run := func() *bstore.ConvergenceRun {
				var seen []string
				for _, r := range h.runsOf("proj1") {
					seen = append(seen, r.ID)
				}
				p.fetch(t, "site")
				require.NoError(t, h.s.startOnPushRun(pushOf("proj1", "guide.md"), "push"))
				return h.awaitView("proj1", seen...)
			}
			p.write(t, "site", "guide.md", "Read [the guide](/v1) first.\n\nPay [10 euros](/pay).\n")
			require.Equal(t, bstore.ConvergenceRunConverged, run().State)
			p.deliver(t)
			drafted, _, _ := strings.Cut(p.read(t, "site", "guide.fr.md"), "\n")
			require.Contains(t, drafted, "(/v1)")
			require.NotContains(t, drafted, "Read ", "the first line is translated")

			// The guide moved, a sentence is new, and the price changed.
			const others = "\n\nSee [the terms](/terms) too.\n\nPay [20 euros](/pay).\n"
			theOutageFake.rewrite(func(reply string) string { return tag.ReplaceAllStringFunc(reply, spoil) })
			p.write(t, "site", "guide.md", "Read [the guide](/v2) first."+others)
			require.Equal(t, bstore.ConvergenceRunParked, run().State)
			assert.Positive(t, theOutageFake.callsWith("the inline codes differ from the source"), "the model is told and asked again")
			p.deliver(t)
			assert.Equal(t, strings.Replace(drafted, "/v1", "/v2", 1)+others, p.read(t, "site", "guide.fr.md"))
		})
	}
}

func wordRun(text string) string {
	return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

func wordHyperlink(id, text string) string {
	return `<w:hyperlink r:id="` + id + `">` + wordRun(text) + `</w:hyperlink>`
}

// wordFile is a Word file with the paragraphs of body. Its links are numbered
// rId1, rId2 and on, in the order of the addresses.
func wordFile(t *testing.T, links []string, body string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + content))
		require.NoError(t, err)
	}
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	add("[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`)
	add("_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rel+`/officeDocument" Target="word/document.xml"/></Relationships>`)
	var rels strings.Builder
	for i, to := range links {
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/hyperlink" Target="%s" TargetMode="External"/>`, i+1, rel, to)
	}
	add("word/_rels/document.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rels.String()+`</Relationships>`)
	add("word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="`+rel+`"><w:body>`+body+`</w:body></w:document>`)
	require.NoError(t, zw.Close())
	return buf.String()
}

// readWordFile is the document part of a Word file, and where each of its
// relationships leads.
func readWordFile(t *testing.T, file string) (body string, leads map[string]string) {
	t.Helper()
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	require.NoError(t, err)
	part := func(name string) string {
		f, err := zr.Open(name)
		require.NoError(t, err)
		defer f.Close()
		b, err := io.ReadAll(f)
		require.NoError(t, err)
		return string(b)
	}
	leads = map[string]string{}
	for _, r := range regexp.MustCompile(`<Relationship [^>]*>`).FindAllString(part("word/_rels/document.xml.rels"), -1) {
		id := regexp.MustCompile(` Id="([^"]*)"`).FindStringSubmatch(r)
		to := regexp.MustCompile(` Target="([^"]*)"`).FindStringSubmatch(r)
		require.Len(t, id, 2)
		require.Len(t, to, 2)
		leads[id[1]] = to[1]
	}
	return part("word/document.xml"), leads
}
