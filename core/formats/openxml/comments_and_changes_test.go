package openxml

// okapi-filter: openxml

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An edit of a workbook or a presentation changes the parts that hold the edited
// text and no other. The record of changes of a shared workbook, the threaded
// comments of both and PowerPoint's own record of changes are parts the reader
// does not parse, so nothing of them is lost, and CheckEdit has no reason to
// refuse the file as it does a Word file with tracked changes.
// TestEditKeepsFormatting checks the same for the public files.

const (
	partRelTypes  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	msRelTypes    = "http://schemas.microsoft.com/office/"
	relationsOpen = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
)

// workbookWithComments is a workbook that has been shared, with the log of one
// changed cell, and with a comment and a reply to it. A threaded comment has a
// plain copy in xl/comments1.xml for versions of Excel that do not show threads.
func workbookWithComments(t *testing.T) []byte {
	t.Helper()
	return buildFidelityPackage(t, []fidelityEntry{
		{"[Content_Types].xml", fidelityContentTypes},
		{"_rels/.rels", fidelityRootRels},
		{"xl/workbook.xml", fidelityWorkbook},
		{"xl/_rels/workbook.xml.rels", relationsOpen +
			`<Relationship Id="rId1" Type="` + partRelTypes + `worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="` + partRelTypes + `sharedStrings" Target="sharedStrings.xml"/>` +
			`<Relationship Id="rId3" Type="` + partRelTypes + `revisionHeaders" Target="revisions/revisionHeaders.xml"/>` +
			`<Relationship Id="rId4" Type="` + partRelTypes + `usernames" Target="revisions/userNames.xml"/>` +
			`<Relationship Id="rId5" Type="` + msRelTypes + `2017/10/relationships/person" Target="persons/person.xml"/>` +
			`</Relationships>`},
		{"xl/worksheets/sheet1.xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="inlineStr"><is><t>The kitchen closes at eight.</t></is></c></row></sheetData><legacyDrawing r:id="rId1"/></worksheet>`},
		{"xl/worksheets/_rels/sheet1.xml.rels", relationsOpen +
			`<Relationship Id="rId1" Type="` + partRelTypes + `vmlDrawing" Target="../drawings/vmlDrawing1.vml"/>` +
			`<Relationship Id="rId2" Type="` + partRelTypes + `comments" Target="../comments1.xml"/>` +
			`<Relationship Id="rId3" Type="` + msRelTypes + `2017/10/relationships/threadedComment" Target="../threadedComments/threadedComment1.xml"/>` +
			`</Relationships>`},
		{"xl/sharedStrings.xml", `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="1" uniqueCount="1"><si><t>Breakfast starts at seven.</t></si></sst>`},
		{"xl/drawings/vmlDrawing1.vml", `<xml xmlns:v="urn:schemas-microsoft-com:vml" xmlns:x="urn:schemas-microsoft-com:office:excel"><v:shape type="#_x0000_t202"><x:ClientData ObjectType="Note"><x:Row>0</x:Row><x:Column>0</x:Column></x:ClientData></v:shape></xml>`},
		{"xl/comments1.xml", `<comments xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><authors><author>tc={6D3F2B80-0A4C-4E0B-9C55-3E1B7D7F0A01}</author></authors>` +
			`<commentList><comment ref="A1" authorId="0" shapeId="0"><text><t>[Threaded comment] Seven or half past? Reply: Seven.</t></text></comment></commentList></comments>`},
		{"xl/threadedComments/threadedComment1.xml", `<ThreadedComments xmlns="http://schemas.microsoft.com/office/spreadsheetml/2018/threadedcomments">` +
			`<threadedComment ref="A1" dT="2026-12-01T09:00:00.00" personId="{0A6B7C1E-1111-4222-8333-444455556666}" id="{6D3F2B80-0A4C-4E0B-9C55-3E1B7D7F0A01}"><text>Seven or half past?</text></threadedComment>` +
			`<threadedComment ref="A1" dT="2026-12-01T09:05:00.00" personId="{0A6B7C1E-1111-4222-8333-444455556667}" id="{6D3F2B80-0A4C-4E0B-9C55-3E1B7D7F0A02}" parentId="{6D3F2B80-0A4C-4E0B-9C55-3E1B7D7F0A01}"><text>Seven.</text></threadedComment>` +
			`</ThreadedComments>`},
		{"xl/persons/person.xml", `<personList xmlns="http://schemas.microsoft.com/office/spreadsheetml/2018/threadedcomments">` +
			`<person displayName="Editor One" id="{0A6B7C1E-1111-4222-8333-444455556666}" userId="one" providerId="None"/>` +
			`<person displayName="Editor Two" id="{0A6B7C1E-1111-4222-8333-444455556667}" userId="two" providerId="None"/></personList>`},
		{"xl/revisions/revisionHeaders.xml", `<headers xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" guid="{8C9DFED8-259D-4F32-8067-BA5A8D7FE065}" revisionId="1" version="2">` +
			`<header guid="{8C9DFED8-259D-4F32-8067-BA5A8D7FE065}" dateTime="2026-12-01T09:00:00" maxSheetId="2" userName="Editor One" r:id="rId1" minRId="1"><sheetIdMap count="1"><sheetId val="1"/></sheetIdMap></header></headers>`},
		{"xl/revisions/_rels/revisionHeaders.xml.rels", relationsOpen +
			`<Relationship Id="rId1" Type="` + partRelTypes + `revisionLog" Target="revisionLog1.xml"/></Relationships>`},
		{"xl/revisions/revisionLog1.xml", `<revisions xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><rcc rId="1" sId="1">` +
			`<oc r="A1" t="inlineStr"><is><t>Breakfast starts at six.</t></is></oc><nc r="A1" t="inlineStr"><is><t>Breakfast starts at seven.</t></is></nc></rcc></revisions>`},
		{"xl/revisions/userNames.xml", `<users xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="0"/>`},
	})
}

// presentationWithComments is a presentation with a comment on a word of its
// text and a reply, and with the record PowerPoint keeps of what each editor of a
// shared file changed.
func presentationWithComments(t *testing.T) []byte {
	t.Helper()
	return buildFidelityPackage(t, []fidelityEntry{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/></Types>`},
		{"_rels/.rels", relationsOpen + `<Relationship Id="rId1" Type="` + partRelTypes + `officeDocument" Target="ppt/presentation.xml"/></Relationships>`},
		{"ppt/presentation.xml", `<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"/>`},
		{"ppt/_rels/presentation.xml.rels", relationsOpen +
			`<Relationship Id="rId1" Type="` + partRelTypes + `slide" Target="slides/slide1.xml"/>` +
			`<Relationship Id="rId2" Type="` + msRelTypes + `2018/10/relationships/authors" Target="authors.xml"/>` +
			`<Relationship Id="rId3" Type="` + msRelTypes + `2016/11/relationships/changesInfo" Target="changesInfos/changesInfo1.xml"/>` +
			`<Relationship Id="rId4" Type="` + msRelTypes + `2015/10/relationships/revisionInfo" Target="revisionInfo.xml"/>` +
			`</Relationships>`},
		{"ppt/slides/slide1.xml", `<p:sld ` + nsPML + `><p:cSld><p:spTree>` + sp("", "", "The ferry leaves at noon.") + sp("", "", "Bring your ticket.") + `</p:spTree></p:cSld>` +
			`<p:extLst><p:ext uri="{6950BFC3-D8DA-4A85-94F7-54DA5524770B}"><p188:commentRel xmlns:p188="http://schemas.microsoft.com/office/powerpoint/2018/8/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:id="rId1"/></p:ext></p:extLst></p:sld>`},
		{"ppt/slides/_rels/slide1.xml.rels", relationsOpen +
			`<Relationship Id="rId1" Type="` + msRelTypes + `2018/10/relationships/comments" Target="../comments/modernComment_100_0.xml"/></Relationships>`},
		{"ppt/comments/modernComment_100_0.xml", `<p188:cmLst xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p188="http://schemas.microsoft.com/office/powerpoint/2018/8/main">` +
			`<p188:cm id="{0B1C2D3E-0001-4000-8000-000000000001}" authorId="{0A6B7C1E-1111-4222-8333-444455556666}" created="2026-12-01T09:00:00.000">` +
			`<ac:txMkLst xmlns:ac="http://schemas.microsoft.com/office/drawing/2013/main/command"><ac:txMk cp="20" len="4"><ac:context len="26" hash="1234567890"/></ac:txMk></ac:txMkLst>` +
			`<p188:replyLst><p188:reply id="{0B1C2D3E-0001-4000-8000-000000000002}" authorId="{0A6B7C1E-1111-4222-8333-444455556667}" created="2026-12-01T09:05:00.000"><p188:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>Yes, noon.</a:t></a:r></a:p></p188:txBody></p188:reply></p188:replyLst>` +
			`<p188:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>Noon on Sundays too?</a:t></a:r></a:p></p188:txBody></p188:cm></p188:cmLst>`},
		{"ppt/authors.xml", `<p188:authorLst xmlns:p188="http://schemas.microsoft.com/office/powerpoint/2018/8/main">` +
			`<p188:author id="{0A6B7C1E-1111-4222-8333-444455556666}" name="Editor One" initials="E1" userId="one" providerId="None"/>` +
			`<p188:author id="{0A6B7C1E-1111-4222-8333-444455556667}" name="Editor Two" initials="E2" userId="two" providerId="None"/></p188:authorLst>`},
		{"ppt/changesInfos/changesInfo1.xml", `<pc:chgInfo xmlns:pc="http://schemas.microsoft.com/office/powerpoint/2013/main/command"><pc:docChgLst><pc:chgData name="Editor One" userId="one" providerId="None" clId="{11111111-2222-4333-8444-555555555555}"/></pc:docChgLst></pc:chgInfo>`},
		{"ppt/revisionInfo.xml", `<p1510:revInfo xmlns:p1510="http://schemas.microsoft.com/office/powerpoint/2015/10/main"><p1510:revLst><p1510:client id="{11111111-2222-4333-8444-555555555555}" v="2" dt="2026-12-01T09:00:00.000"/></p1510:revLst></p1510:revInfo>`},
	})
}

func TestEditKeepsCommentsAndTheRecordOfChanges(t *testing.T) {
	cases := []struct {
		file          string
		pkg           func(*testing.T) []byte
		was, now      string
		part, content string // the part that holds the edited text
	}{
		{"shared-text.xlsx", workbookWithComments, "seven", "half past seven", "xl/sharedStrings.xml", "<t>Breakfast starts at half past seven.</t>"},
		{"text-in-the-cell.xlsx", workbookWithComments, "eight", "nine", "xl/worksheets/sheet1.xml", "<t>The kitchen closes at nine.</t>"},
		{"slide.pptx", presentationWithComments, "noon", "one", "ppt/slides/slide1.xml", "<a:t>The ferry leaves at one.</a:t>"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			original := tc.pkg(t)
			w := NewWriter()
			w.SetOriginalContent(original)
			require.NoError(t, w.CheckEdit())

			edited := editSourceInPlace(t, original, tc.file, func(b *model.Block) {
				if at := strings.Index(b.SourceText(), tc.was); at >= 0 {
					b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{Start: at, End: at + len(tc.was), Replacement: tc.now}}))
				}
			})
			assert.Equal(t, []string{tc.part}, changedParts(t, original, edited))
			got := string(zipPart(t, edited, tc.part))
			assert.Contains(t, got, tc.content)
			assert.Equal(t, string(zipPart(t, original, tc.part)), strings.Replace(got, tc.now, tc.was, 1), "only the word changed")
		})
	}
}

// changedParts lists the parts of two packages with the same entries whose
// content differs.
func changedParts(t *testing.T, original, edited []byte) []string {
	t.Helper()
	before, after := zipEntries(t, original), zipEntries(t, edited)
	var changed []string
	for name, data := range before {
		require.Contains(t, after, name)
		if !bytes.Equal(data, after[name]) {
			changed = append(changed, name)
		}
	}
	assert.Len(t, after, len(before))
	slices.Sort(changed)
	return changed
}
