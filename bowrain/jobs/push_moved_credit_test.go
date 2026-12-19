package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A person who wrote a translation by hand counts as its writer wherever a
// push copies that wording in the project, beside the pusher who copied it, so
// the workspace policy refuses them as its approver at the new path too.

// byHand is a write by hand of the French translation of "hello" in item.
func byHand(item, french, source string) venue.EditionWrite {
	return venue.EditionWrite{ItemName: item, Unit: "hello", Variant: "fr", Revision: frRevision(french),
		Basis: srcRevision(source), Writer: venue.WriterPerson, Origin: "apply"}
}

// approval is a decision approving the French translation of "hello" in item.
func approval(item, french, source string) venue.UnitDecision {
	d := helloRecord(item, french, model.TargetStatusEstablished, laterAt)
	d.Basis = srcRevision(source)
	return d
}

// refusedFor is the reason the report gives for the unit of item, or empty.
func refusedFor(report venue.PushGovernance, item string) string {
	for _, u := range report.Units {
		if u.ItemName == item && u.Unit == "hello" {
			return u.Reason
		}
	}
	return ""
}

// approve is a push by actor, who may review, that approves the translation
// of item the files hold. It marks that block approved in files.
func approve(p *movedProject, t *testing.T, actor string, files map[string][]*model.Block, item, french, source string) venue.PushGovernance {
	t.Helper()
	for _, b := range files[item] {
		if b.ID == "hello" {
			b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
		}
	}
	return p.push(t, treePush{actor: actor, mayReview: true, mode: platauth.SoDBlock, send: []string{item},
		files: files, decisions: []venue.UnitDecision{approval(item, french, source)}})
}

func TestAWriterCannotApproveTheirWordingAfterSomeoneElseSwapsTheFiles(t *testing.T) {
	for name, declared := range map[string][]venue.EditionWrite{
		"the swap declares its write": {byHand(beforeMov, "Bonsoir", "Good evening")},
		"the swap declares no writes": nil,
	} {
		t.Run(name, func(t *testing.T) { swapAndApprove(t, declared) })
	}
}

// swapAndApprove has a writer write b.json's French by hand, a mover swap
// en.json and b.json declaring writes, and the writer then approve their
// wording at its new path.
func swapAndApprove(t *testing.T, writes []venue.EditionWrite) {
	const writer, mover = "u-writer", "u-mover"
	p := newMovedProject(t)
	p.push(t, treePush{actor: writer, mayReview: true, mode: platauth.SoDBlock, send: []string{"b.json"},
		files: map[string][]*model.Block{
			beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
			"b.json":  {evening(model.TargetStatusTranslated)},
		},
		writes: []venue.EditionWrite{byHand("b.json", "Bonsoir", "Good evening")}})

	after := map[string][]*model.Block{
		beforeMov: {evening(model.TargetStatusTranslated)},
		"b.json":  {hello("Bonjour", model.TargetStatusEstablished), bye()},
	}
	p.push(t, treePush{actor: mover, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov, "b.json"},
		files: after, writes: writes,
		decisions: []venue.UnitDecision{helloRecord("b.json", "Bonjour", model.TargetStatusEstablished, laterAt)}})

	report := approve(p, t, writer, after, beforeMov, "Bonsoir", "Good evening")
	assert.Equal(t, venue.RefusedMovedOwnWork, refusedFor(report, beforeMov), "%+v", report)
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))

	report = approve(p, t, "u-other", after, beforeMov, "Bonsoir", "Good evening")
	assert.Empty(t, report.Units, "somebody who wrote neither copy approves it")
	assert.Equal(t, model.TargetStatusEstablished, p.status(t, beforeMov, "hello"))
}

func TestEachWriterInAChainOfMovesIsCreditedAtTheNextPath(t *testing.T) {
	const mover = "u-mover"
	p := newMovedProject(t)
	block := func(source, french string) *model.Block {
		return reviewedBlock("hello", source, "fr", french, model.TargetStatusTranslated)
	}
	before := map[string][]*model.Block{
		beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
		"a.json":  {block("First", "Premier")},
		"b.json":  {block("Second", "Deuxieme")},
		"c.json":  {block("Third", "Troisieme")},
	}
	p.push(t, treePush{actor: "u-a", mayReview: true, mode: platauth.SoDBlock, send: []string{"a.json", "b.json", "c.json"},
		files: before, writes: []venue.EditionWrite{byHand("a.json", "Premier", "First")}})
	p.push(t, treePush{actor: "u-b", mayReview: true, mode: platauth.SoDBlock, files: before,
		writes: []venue.EditionWrite{byHand("b.json", "Deuxieme", "Second")}})

	after := map[string][]*model.Block{
		beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
		"a.json":  {block("Fourth", "Quatrieme")},
		"b.json":  {block("First", "Premier")},
		"c.json":  {block("Second", "Deuxieme")},
	}
	p.push(t, treePush{actor: mover, mayReview: true, mode: platauth.SoDBlock, send: []string{"a.json", "b.json", "c.json"},
		files: after, writes: []venue.EditionWrite{
			byHand("a.json", "Quatrieme", "Fourth"), byHand("b.json", "Premier", "First"), byHand("c.json", "Deuxieme", "Second"),
		}})

	report := approve(p, t, "u-a", after, "b.json", "Premier", "First")
	assert.Equal(t, venue.RefusedMovedOwnWork, refusedFor(report, "b.json"), "%+v", report)
	report = approve(p, t, "u-b", after, "c.json", "Deuxieme", "Second")
	assert.Equal(t, venue.RefusedMovedOwnWork, refusedFor(report, "c.json"), "%+v", report)
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, "b.json", "hello"))
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, "c.json", "hello"))
}

func TestAWriterIsCreditedWhenTheirWordingIsCopiedAndThenReplacedInALaterPush(t *testing.T) {
	const writer, mover = "u-writer", "u-mover"
	p := newMovedProject(t)
	p.push(t, treePush{actor: writer, mayReview: true, mode: platauth.SoDBlock, send: []string{"b.json"},
		files: map[string][]*model.Block{
			beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
			"b.json":  {evening(model.TargetStatusTranslated)},
		},
		writes: []venue.EditionWrite{byHand("b.json", "Bonsoir", "Good evening")}})

	copied := map[string][]*model.Block{
		beforeMov: {evening(model.TargetStatusTranslated), bye()},
		"b.json":  {evening(model.TargetStatusTranslated)},
	}
	p.push(t, treePush{actor: mover, mayReview: true, mode: platauth.SoDBlock, send: []string{beforeMov},
		files: copied, writes: []venue.EditionWrite{byHand(beforeMov, "Bonsoir", "Good evening")}})

	replaced := map[string][]*model.Block{
		beforeMov: {evening(model.TargetStatusTranslated), bye()},
		"b.json":  {reviewedBlock("hello", "Good evening", "fr", "Bonne soiree", model.TargetStatusTranslated)},
	}
	p.push(t, treePush{actor: mover, mayReview: true, mode: platauth.SoDBlock, send: []string{"b.json"},
		files: replaced, writes: []venue.EditionWrite{byHand("b.json", "Bonne soiree", "Good evening")}})

	report := approve(p, t, writer, replaced, beforeMov, "Bonsoir", "Good evening")
	assert.Equal(t, venue.RefusedMovedOwnWork, refusedFor(report, beforeMov), "%+v", report)
	assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
}

func TestAWriterIsCreditedWhenTheirWordingLeavesItsPathAndArrivesAtAnother(t *testing.T) {
	for name, gone := range map[string]map[string][]*model.Block{
		// b.json is deleted.
		"the file is deleted": {},
		// b.json stays without the paragraph.
		"the paragraph is deleted": {"b.json": {bye()}},
		// b.json keeps the paragraph without its French translation.
		"the translation is dropped": {"b.json": {untranslatedEvening()}},
	} {
		t.Run(name, func(t *testing.T) {
			const writer, mover = "u-writer", "u-mover"
			p := newMovedProject(t)
			p.push(t, treePush{actor: writer, mayReview: true, mode: platauth.SoDBlock, send: []string{"b.json"},
				files: map[string][]*model.Block{
					beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()},
					"b.json":  {evening(model.TargetStatusTranslated)},
				},
				writes: []venue.EditionWrite{byHand("b.json", "Bonsoir", "Good evening")}})

			// One push takes the wording out of b.json and puts it in en.json,
			// declaring no writes.
			after := map[string][]*model.Block{beforeMov: {evening(model.TargetStatusTranslated), bye()}}
			send := []string{beforeMov}
			for path, blocks := range gone {
				after[path] = blocks
				send = append(send, path)
			}
			p.push(t, treePush{actor: mover, mayReview: true, mode: platauth.SoDBlock, send: send, files: after})

			report := approve(p, t, writer, after, beforeMov, "Bonsoir", "Good evening")
			assert.Equal(t, venue.RefusedMovedOwnWork, refusedFor(report, beforeMov), "%+v", report)
			assert.Equal(t, model.TargetStatusTranslated, p.status(t, beforeMov, "hello"))
		})
	}
}

// untranslatedEvening is evening with no French translation.
func untranslatedEvening() *model.Block {
	b := evening(model.TargetStatusTranslated)
	b.RemoveEdition(model.Variant("fr"))
	return b
}
