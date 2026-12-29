package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// The kinds of card the context deck holds.
const (
	deckKindVoiceRule = "voice_rule"
	deckKindConcept   = "concept"
	deckKindTermRule  = "term_rule"
	deckKindNote      = "note"
)

// deckKindOrder is the order the deck deals its kinds in: the voice first,
// then the terms, then the rules and notes recorded in the ledger. A
// term-translation card is dealt with the candidate terms or after its
// concept (contextDeckRank, followConcepts), and is counted by kind only
// when the deck holds one.
var deckKindOrder = []string{deckKindVoiceRule, deckKindConcept, deckKindTermRule, deckKindNote}

// The actions a context card offers. Edit is offered beside keep on a card
// whose wording the reviewer may change as they keep it: the decision is a
// keep that carries the reviewer's wording in text.
const (
	deckActionKeep   = "keep"
	deckActionEdit   = "edit"
	deckActionReject = "reject"
	deckActionLater  = "later"
)

// The two lists of pattern rules in a voice profile, as they are on a card.
const (
	deckListProhibited = "prohibited"
	deckListRequired   = "required"
)

// contextDeckCard is one context item waiting for a person to review it at
// its current revision.
type contextDeckCard struct {
	// decides reports that the reader's keep takes effect: the reader holds
	// what the card's kind needs, at its coordinates.
	decides bool
	// waiting are the operations that wait for review to settle the item,
	// and waitingBy the members who sent them. A keep of the card approves
	// them: it follows the change-set rule (judge).
	waiting, waitingBy []string
	// governs reports that keeping the item changes a governed rule in
	// force, so the keeper needs the review permission too.
	governs bool
	// secondPerson reports that keeping the item is a change that needs a
	// second person under every separation-of-duties policy: its author never
	// keeps it, unless nobody else can.
	secondPerson bool
	// decidedBy reports whether another reviewer, who holds the permission
	// need, decides the item where it applies. Without it every other reviewer
	// counts as one who does.
	decidedBy func(other *termDecider, need platauth.Permission) (bool, error)
	// alone reports that the reader decides the item although no other person
	// can (deckReviewer.alone). judge sets it, and it is asked once at most.
	alone func() bool
	// Approval is what the operations that wait to settle the item change,
	// for the reviewer to see before keeping the card.
	Approval *contextReview `json:"approval,omitempty"`
	// scanConcept is the concept a scan candidate card names the scan as
	// proposing, and scanRequesters the members the concept records as
	// having requested the scan. Both count only when the log shows the
	// scan's system writes alone put the concept (scanWork).
	scanConcept    string
	scanRequesters []string
	// claimedRule is the word rule a candidate's properties claim the
	// corrections loop proposed (termcandidate.ClaimedRule), and rule the
	// same once scanWork has verified it: the log shows the server alone
	// wrote the concept, and the profile belongs to the workspace. Only rule
	// decides anything.
	claimedRule, rule *proposedRule
	// selfReview reports that the reader directed the agent or tool work
	// the card shows, so their keep is a self-review the audit log records
	// (recordSelfReview).
	selfReview bool
	Item       contextop.ItemRef `json:"item"`
	Kind       string            `json:"kind"`
	Revision   string            `json:"revision"`
	// BaseRevision names what the card showed, and a decision that writes the
	// terms sends it back and acts at it. A concept card's is the revision in
	// the terms store, which covers the whole concept. A proposed target
	// term's covers the concept without its terms in further languages
	// (termcandidate.TranslationRevision), so the proposals of one concept are
	// decided one after another. A suggested write's covers what a keep would
	// change (admission.Effect.Revision).
	BaseRevision string `json:"base_revision,omitempty"`
	// Status is the ledger status of a term rule or a note: suggested,
	// established or contested.
	Status string `json:"status,omitempty"`
	// Term is a term rule: the form to avoid, its other forms and what to
	// write instead.
	Term *contextDeckTermRule `json:"term,omitempty"`
	// Terms are a concept's terms, the project's source language first.
	Terms []contextDeckConceptTerm `json:"terms,omitempty"`
	// Pattern is a voice rule.
	Pattern *contextDeckPattern `json:"pattern,omitempty"`
	// Writes is what keeping a suggested write of terms (suggested_terms.go)
	// would leave of each concept it adds or changes. A term proposed in one
	// language writes one concept, listed with its terms in that language and
	// the source language, as the proposed wording leaves it. Removed is the
	// concepts that would no longer apply in the project. Each lists at most
	// suggestedTermsShown, and its count says how many there are. Links is the
	// relations between concepts it would add, change and remove. Terms and
	// Text are the first write's.
	Writes       []contextDeckWrite   `json:"writes,omitempty"`
	WriteCount   int                  `json:"write_count,omitempty"`
	Removed      []contextDeckRemoval `json:"removed,omitempty"`
	RemovedCount int                  `json:"removed_count,omitempty"`
	Links        *contextDeckLinks    `json:"links,omitempty"`
	// Text is a note's prose or a concept's definition.
	Text string `json:"text,omitempty"`
	// Language is the language the item governs, when it names one.
	Language string `json:"language,omitempty"`
	// Flags are fails, advisory, competitor and do_not_translate.
	Flags  []string          `json:"flags,omitempty"`
	Where  contextDeckWhere  `json:"where"`
	Author contextDeckAuthor `json:"author"`
	At     time.Time         `json:"at,omitzero"`
	// Review is an earlier attestation of an older revision: the item
	// changed since it was reviewed.
	Review *contextop.Review `json:"review,omitempty"`
	// OwnWork says the reviewer wrote the item by hand.
	OwnWork bool `json:"own_work"`
	// Basis is what a keep would record.
	Basis   contextop.ReviewBasis `json:"basis,omitempty"`
	Actions []string              `json:"actions"`
	// KeepRefused says why the card offers no keep to this reader, when it
	// offers none (keepRefused*). A client shows the reason; it decides
	// nothing from it.
	KeepRefused string `json:"keep_refused,omitempty"`
	// DropRefused is why the card of a voice rule has no reject for this
	// reader, when it has none (dropRefused*).
	DropRefused string `json:"drop_refused,omitempty"`
	// Lapsed says that the item was kept once and waits for an answer again.
	Lapsed *contextDeckLapse `json:"lapsed,omitempty"`
	// Suggests says a keep stands as the reader's suggestion, which somebody
	// who may decide the item decides.
	Suggests bool `json:"suggests,omitempty"`
	// Origin is the bulk operation that brought the item in or last changed
	// it: an import of a context file, or a whole voice-profile write.
	Origin *contextDeckOrigin `json:"origin,omitempty"`
	// Reviewed says that nobody is asked about the item at its current
	// revision: an attestation covers it, or the owner of the workspace decided
	// it alone. Only a listing of an origin's items deals reviewed ones.
	Reviewed bool `json:"reviewed,omitempty"`
	// SelfReview is the self-review of the item at its current revision: the
	// member who directed the agent's work has seen and checked it, and a
	// peer's keep decides it (contextop.BasisSelfReview).
	SelfReview *contextDeckSelfReview `json:"self_review,omitempty"`
	// awaitsPeer says the reader self-reviewed the card at its current
	// revision: it has moved to a peer, and their deck leaves it out.
	awaitsPeer bool
	// Proposed says the card is a candidate term: a concept whose
	// source-language term is proposed. Keep makes it a term of the project
	// (its proposed term becomes preferred); reject deletes it and records
	// that it is not a term, so no later scan proposes it again.
	Proposed bool `json:"proposed,omitempty"`
	// Reach is how many blocks of the project use a candidate, as the scan
	// that filed it counted them.
	Reach *contextDeckReach `json:"reach,omitempty"`
	// Translation is the target term a term-translation card proposes.
	Translation *contextDeckTranslation `json:"translation,omitempty"`
	// may is what the reader may do about a candidate or a proposed target
	// term, whose concept is concept.
	may     termDecision
	concept termtypes.Concept
	// stands is a concept card's concept, and runs are what the owner decided of
	// it (settlesAlone).
	stands termtypes.Concept
	runs   conceptRuns
}

// contextDeckReach is the blocks that use a candidate term, in all and per
// collection, most first.
type contextDeckReach struct {
	Blocks      int                          `json:"blocks"`
	Collections []contextDeckCollectionReach `json:"collections"`
}

type contextDeckCollectionReach struct {
	Name   string `json:"name"`
	Blocks int    `json:"blocks"`
}

// reachBlocks is a card's reach, zero when it carries none.
func (card contextDeckCard) reachBlocks() int {
	if card.Reach == nil {
		return 0
	}
	return card.Reach.Blocks
}

// contextDeckRank is where a card's group sits in the deck: candidate terms
// and proposed translations of terms first, because a term decided once
// governs every block that uses it, then the kinds in deckKindOrder.
func contextDeckRank(card contextDeckCard) int {
	if card.Proposed || card.Kind == deckKindTermTranslation {
		return -1
	}
	return slices.Index(deckKindOrder, card.Kind)
}

// The kinds of bulk operation an origin names.
const (
	originKindImport    = "import"
	originKindVoiceEdit = "voice_edit"
)

// contextDeckOrigin is the bulk operation that brought an item in: who ran
// it, from where, when, and how many items it carried. The deck deals the
// items, never the operation, because keeping the operation would vouch for
// every item it carried unseen.
type contextDeckOrigin struct {
	// ID is the operation's id, which the origin listing takes.
	ID    string `json:"id"`
	Short string `json:"short"`
	// Kind is import or voice_edit.
	Kind string `json:"kind"`
	// Source is what an import read: terms, memory, voice or decisions.
	Source string `json:"source,omitempty"`
	// Path is the file an import read.
	Path string `json:"path,omitempty"`
	// Profile is the voice profile a voice edit wrote.
	Profile string `json:"profile,omitempty"`
	// Count is how many items an import carried, or how many fields a voice
	// edit changed. Zero when the operation did not record it.
	Count  int               `json:"count,omitempty"`
	Author contextDeckAuthor `json:"author"`
	At     time.Time         `json:"at"`
	// Note is what the person said about the operation.
	Note string `json:"note,omitempty"`
	// imported is what an import read, with the agent the file's git
	// history names (writtenAuthor).
	imported *contextop.ImportSource
}

// proposedRule is a word rule a voice profile's corrections proposed as a
// candidate (termcandidate.FileRule), and the profile they were made under.
type proposedRule struct {
	rule      coreprofile.SuggestedRule
	profileID string
}

type contextDeckTermRule struct {
	Term        string   `json:"term"`
	Replacement string   `json:"replacement,omitempty"`
	Forms       []string `json:"forms,omitempty"`
	// WordForms are the forms of the words that a person accepted with the rule.
	WordForms []coreprofile.FormOffer `json:"word_forms,omitempty"`
}

type contextDeckConceptTerm struct {
	Text   string `json:"text"`
	Locale string `json:"locale"`
	Status string `json:"status,omitempty"`
	// Competitor marks a rival's name.
	Competitor bool            `json:"competitor,omitempty"`
	Forms      []string        `json:"forms,omitempty"`
	Validity   *graph.Validity `json:"validity,omitempty"`
}

type contextDeckPattern struct {
	// List is prohibited or required.
	List        string `json:"list"`
	Regex       string `json:"regex"`
	Description string `json:"description,omitempty"`
	// Rate is the ceiling, as "count per words", when the rule is one.
	Rate string `json:"rate,omitempty"`
	// Profile is the voice profile's name.
	Profile string `json:"profile,omitempty"`
	// Words are the words and phrases the regex matches, when it is a short
	// list of them (profile.PatternWords). A reader can judge those without
	// reading the regex.
	Words []string `json:"words,omitempty"`
}

// contextDeckWhere is where an item applies.
type contextDeckWhere struct {
	// Level is project or workspace.
	Level       string            `json:"level"`
	Coordinates map[string]string `json:"coordinates,omitempty"`
	// In is the part of the project an item with coordinates applies to: its
	// collections, or the files in them (placeCards).
	In        *rulesview.Where `json:"in,omitempty"`
	ValidFrom *time.Time       `json:"valid_from,omitempty"`
	ValidTo   *time.Time       `json:"valid_to,omitempty"`
}

// contextDeckAuthor is who wrote an item, as its store recorded it.
type contextDeckAuthor struct {
	// Kind is person, agent or tool.
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Session string `json:"session,omitempty"`
	// Host is the agent host a person recorded the item from: the actor's
	// AgentHost, or for an operation a released client wrote, read from its
	// note (contextop.Record.Said).
	Host string `json:"host,omitempty"`
	// OnBehalfOf names the member an agent or a tool ran for, when the store
	// records it: the member who issued the token a tool pushed with.
	OnBehalfOf string `json:"on_behalf_of,omitempty"`
	// AgentAuthored says an agent or a tool wrote the item, or a person in an
	// agent host's shell.
	AgentAuthored bool `json:"agent_authored"`
	// userID is the member the store names, when it names one by id.
	userID string
	// directedBy are the members the records link to agent or tool work:
	// the member who pushed it and the person who recorded it. Under the
	// block policy agent work with none of them has nobody who answers for
	// it (judge).
	directedBy []string
	// importer is the member who pushed the import an agent's item came in
	// with, when the agent is named only by the file's git history. The
	// card is judged by the importer (judged); the agent is shown.
	importer *contextDeckAuthor
}

// contextDeckSelfReview is who self-reviewed an item, and when.
type contextDeckSelfReview struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// contextDeckCounts counts the cards by kind and by who wrote them.
// Proposed counts the candidate terms among the concepts.
type contextDeckCounts struct {
	Total    int            `json:"total"`
	ByKind   map[string]int `json:"by_kind"`
	Proposed int            `json:"proposed"`
	Agent    int            `json:"agent"`
	Person   int            `json:"person"`
	// Mine counts the reader's own cards: the agent or tool work they
	// directed, and what they wrote. Total, ByKind, Proposed, Agent and Person
	// leave out what they wrote and may not keep, as the deck does.
	Mine int `json:"mine"`
}

// ownWorkRefused reports that the reader wrote the card and may not keep it:
// it waits for another person, so it stays out of the reader's working deck
// and shows, read-only, under Mine.
func (card contextDeckCard) ownWorkRefused() bool {
	return card.KeepRefused == keepRefusedOwnWork
}

// mine reports that the card is the reader's own: work they directed, or
// work they wrote. An owner who decides alone is not told which work is theirs.
func (card contextDeckCard) mine() bool {
	return card.selfReview || card.ownWorkRefused() || card.Basis == contextop.BasisSelfWarned
}

// namesAgent reports that an agent co-authored the item: an agent wrote it,
// a person recorded it in an agent host, or the import's history names an
// agent. A tool run with no agent named is the member's run, not a
// co-authorship.
func (a contextDeckAuthor) namesAgent() bool {
	return a.importer != nil || a.Kind == string(optypes.ActorAgent) || (a.AgentAuthored && a.Host != "")
}

func countDeck(cards []contextDeckCard) contextDeckCounts {
	out := contextDeckCounts{ByKind: map[string]int{}}
	for _, k := range deckKindOrder {
		out.ByKind[k] = 0
	}
	for _, c := range cards {
		if c.mine() {
			out.Mine++
		}
		if c.ownWorkRefused() {
			continue
		}
		out.Total++
		out.ByKind[c.Kind]++
		if c.Proposed {
			out.Proposed++
		}
		switch {
		case c.Author.namesAgent():
			out.Agent++
		case !c.Author.AgentAuthored:
			out.Person++
		}
	}
	return out
}

// Values of the deck's ?coauthored= filter.
const (
	// deckCoAuthoredAgent keeps the cards an agent co-authored.
	deckCoAuthoredAgent = "agent"
	// deckCoAuthoredMine keeps the reader's own cards: the work they
	// directed, and what they wrote, read-only.
	deckCoAuthoredMine = "mine"
)

// coAuthoredFilter narrows cards to those the ?coauthored= value names. A
// card the reader wrote and may not keep shows only under Mine. It reports
// false for a value that names none.
func coAuthoredFilter(cards []contextDeckCard, value string) ([]contextDeckCard, bool) {
	switch value {
	case "":
		return slices.DeleteFunc(cards, contextDeckCard.ownWorkRefused), true
	case deckCoAuthoredAgent:
		return slices.DeleteFunc(cards, func(c contextDeckCard) bool { return c.ownWorkRefused() || !c.Author.namesAgent() }), true
	case deckCoAuthoredMine:
		return slices.DeleteFunc(cards, func(c contextDeckCard) bool { return !c.mine() }), true
	}
	return nil, false
}

// deckReviewer is who reads the deck: their id and name, and what they may do in
// the project.
type deckReviewer struct {
	userID string
	name   string
	perms  platauth.Permission
	reach  platauth.CoordinateReach
	// solo reports that nobody else may decide what the deck deals. alone
	// answers it for one card, from what each other reviewer of the workspace
	// may do about it, and holds only for a reader who owns the workspace
	// (Server.aloneIn). Without either the reader is not alone.
	solo  bool
	alone func(may func(other *termDecider) (bool, error)) bool
	// languages are the target languages the reviewer may review; empty is
	// every language.
	languages []string
	// sod is the workspace's separation-of-duties policy (reviewerSoD).
	sod platauth.SoDMode
	// person reports that a person signed in: the request's token is
	// neither a tool's nor a project's claim token. Only a person approves
	// a change that waits for review.
	person bool
	// signedIn reports a person who signed in themselves: no API token
	// authenticated the request, one of their own included.
	signedIn bool
	// terms answers what the reader may do about a term the server puts to
	// them. A deal for no reader in particular has none.
	terms *termDecider
}

// decidesOwn reports whether the reader may decide about their own work: the
// separation-of-duties policy is off or warns, and they signed in themselves. A
// policy that is not set here counts as block.
func (rv deckReviewer) decidesOwn() bool {
	return rv.signedIn && (rv.sod == platauth.SoDOff || rv.sod == platauth.SoDWarn)
}

// aloneIn answers for the owner of the workspace wsID whether no other reviewer
// may decide an item (deckReviewer.alone), and with no for anybody else. The
// other reviewers are read once, when it is first asked.
func (s *Server) aloneIn(ctx context.Context, wsID, userID string) func(may func(other *termDecider) (bool, error)) bool {
	others := admission.ReadOnce(s.otherReviewers())
	deciders := map[string]*termDecider{}
	return func(may func(other *termDecider) (bool, error)) bool {
		theirs, owns := admission.AskOthers(ctx, others, nil, wsID, userID, 1, func(_ context.Context, member principal.Member) ([][]bool, error) {
			other, read := deciders[member.UserID]
			if !read {
				other = s.deciderAt(wsID, member.At)
				deciders[member.UserID] = other
			}
			could, err := may(other)
			return [][]bool{{could}}, err
		})
		return owns && theirs[0].Nothing()
	}
}

// decidedIn is contextDeckCard.decidedBy for an item of a project that a
// reviewer decides who holds the permission there and whom reaches passes.
func decidedIn(projectID string, reaches func(d *termDecider, p principal.Principal) (bool, error)) func(*termDecider, platauth.Permission) (bool, error) {
	return func(d *termDecider, need platauth.Permission) (bool, error) {
		p, err := d.principal(projectID)
		if err != nil || !p.Project.Has(need) {
			return false, err
		}
		return reaches(d, p)
	}
}

// reachesEverywhere passes a reviewer without a limit to one region.
func reachesEverywhere(_ *termDecider, p principal.Principal) (bool, error) {
	return p.Coordinates.Unconstrained(), nil
}

// decidesTerm is contextDeckCard.decidedBy for a term that the server puts to a
// person in the project. A term they keep becomes the preferred one, which
// needs the review permission too.
func decidesTerm(ctx context.Context, project *platstore.Project, cp termtypes.Concept) func(*termDecider, platauth.Permission) (bool, error) {
	return decidedIn(project.ID, func(d *termDecider, p principal.Principal) (bool, error) {
		if !p.Project.Has(reviewPermission) {
			return false, nil
		}
		may, err := d.may(ctx, project.ID, project.DefaultSourceLanguage, cp)
		return may == termDecides, err
	})
}

// in is the reviewer as they read what waits in another project of the
// workspace.
func (rv deckReviewer) in(projectID string) (deckReviewer, error) {
	p, err := rv.terms.principal(projectID)
	if err != nil {
		return rv, err
	}
	rv.perms, rv.reach = p.Project, p.Coordinates
	return rv, nil
}

// deckSource is what the deck of one project is dealt from.
type deckSource struct {
	wsID    string
	wsSlug  string
	project *platstore.Project
	key     workspace.ProjectKey
	records []contextop.Record
	// pushers names who pushed each operation, by id, as the server stamped
	// the copy it accepted first.
	pushers map[string]platstore.Pusher
	// decided names the member who decided an operation, by id, where that
	// is not who pushed it (deciders).
	decided map[string]string
	// log is the project's log in the order the server accepted it.
	log []admission.Entry
	// waiting are the operations of the log that wait for review, each with
	// the member whose push sent it.
	waiting map[string]string
	// waitsOn looks up what of waiting settles a suggestion
	// (admission.WaitingOn). It is nil where no log was read.
	waitsOn func(id string) (ids, senders []string)
	// decidedAlone are the operations of the log that the owner of the workspace
	// decided while nobody else could approve them.
	decidedAlone map[string]bool
	// lapsed are the rules whose answer takes no effect any more, with why
	// (admission.LapsedIn).
	lapsed map[string]workspace.Lapse
}

// memberOf is the user id of the member who recorded or decided the
// operation id as a person, or "" when no push names one: a tool pushed it,
// or a claim token did.
func (src deckSource) memberOf(id string) string {
	if by := src.decided[id]; by != "" {
		return by
	}
	if p := src.pushers[id]; p.Tool == "" {
		return p.UserID
	}
	return ""
}

// named reports that name is one the log records the reviewer under: the name
// they are shown by, or their id while they had none to show. Two members can
// share a name, so it is asked only where no user id is known. It is no proof
// of who wrote the record: a claim token's push says whatever name its client
// put there, and a member who changes their name is no longer matched.
func (rv deckReviewer) named(name string) bool {
	return name != "" && (name == rv.name || name == rv.userID)
}

// recorded reports that the reviewer recorded r themselves.
func (src deckSource) recorded(rv deckReviewer, r *contextop.Review) bool {
	if id := src.memberOf(r.ID); id != "" {
		return id == rv.userID
	}
	return rv.named(r.By.Name)
}

// dealApprovals shows, on each card that settles a change waiting for
// review, what the change does, all read at once.
func (s *Server) dealApprovals(ctx context.Context, src deckSource, cards []contextDeckCard) error {
	var at []int
	var groups [][]string
	for i := range cards {
		if len(cards[i].waiting) > 0 {
			at = append(at, i)
			groups = append(groups, cards[i].waiting)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	approvals, err := s.waitingApprovals(ctx, src.project.ID, src.key, groups)
	if admission.IsNotWaiting(err) {
		// A change was decided after the deck read the log: its card shows
		// no approval, and a keep of it is refused as stale.
		return nil
	}
	if err != nil {
		return err
	}
	names := map[string]string{}
	for g, i := range at {
		cards[i].Approval = approvals[g]
		cards[i].Approval.ProposedBy = s.namesOf(ctx, cards[i].waitingBy, names)
	}
	return nil
}

// namesOf are the shown names of the members ids name, those known. names
// caches the answers of one deal, as memberName does.
func (s *Server) namesOf(ctx context.Context, ids []string, names map[string]string) []string {
	var out []string
	for _, id := range ids {
		if name, ok := s.memberName(ctx, id, names); ok {
			out = append(out, name)
		}
	}
	return out
}

// waitingFor is what waits for review to settle the ledger item id
// (admission.WaitingOn).
func (src deckSource) waitingFor(id string) (ids, senders []string) {
	if src.waitsOn == nil {
		return nil, nil
	}
	return src.waitsOn(id)
}

// asked reads which suggestions of the project's log a card asks about. A
// suggested edit of a voice is never a card (contextop.Record.Bulk), so no
// voice is read.
func (src deckSource) asked() rulesview.Waiting {
	return rulesview.WaitingIn(src.records, src.key, rulesview.Voices{})
}

// waitingForAny is waitingFor for several items that say the same.
func (src deckSource) waitingForAny(items []string) (ids, senders []string) {
	add := func(to, more []string) []string {
		for _, x := range more {
			if !slices.Contains(to, x) {
				to = append(to, x)
			}
		}
		return to
	}
	for _, item := range items {
		waiting, by := src.waitingFor(item)
		ids, senders = add(ids, waiting), add(senders, by)
	}
	return ids, senders
}

// readWaiting reads the log of a project into src, with what of it waits for
// review.
func (s *Server) readWaiting(ctx context.Context, projectID string, src *deckSource) (err error) {
	if src.key, src.log, src.waiting, err = s.projectWaiting(ctx, projectID); err != nil {
		return err
	}
	src.waitsOn = admission.WaitingOn(src.log, src.waiting)
	return nil
}

// opAuthor reads who wrote a ledger operation.
func opAuthor(r contextop.Record) contextDeckAuthor {
	kind := r.Actor.Kind
	if kind == "" {
		kind = optypes.ActorPerson
	}
	a := contextDeckAuthor{Kind: string(kind), Name: r.Actor.Name, Session: r.Actor.Session, OnBehalfOf: r.Actor.OnBehalfOf}
	_, a.Host = r.Said()
	a.AgentAuthored = kind != optypes.ActorPerson || a.Host != ""
	return a
}

// recordAuthor is opAuthor with the member behind a person's operation: the
// one the log knows by id (memberOf), shown by their name, or by none when
// they have none to show. Where no push names a member, an actor recorded
// under a member's user id is that member, and any other name is only a name.
//
// An agent's or a tool's operation is directed by the member who pushed its
// segment, the member a tool token's issuer is.
func (s *Server) recordAuthor(ctx context.Context, r contextop.Record, src deckSource, names map[string]string) contextDeckAuthor {
	a := opAuthor(r)
	if a.Kind == string(optypes.ActorPerson) && a.Name != "" {
		if id := src.memberOf(r.ID); id != "" {
			a.userID = id
			a.Name, _ = s.memberName(ctx, id, names)
		} else if name, ok := s.memberName(ctx, a.Name, names); ok {
			a.userID, a.Name = a.Name, name
		}
	}
	// A tool's stamp names the member who issued its token by id.
	if a.OnBehalfOf != "" {
		if name, ok := s.memberName(ctx, a.OnBehalfOf, names); ok {
			a.OnBehalfOf = name
		}
	}
	if a.AgentAuthored {
		a.directedBy = directors(src.pushers[r.ID].UserID, a.userID)
	}
	return a
}

// memberName is the shown name (personName) of the member userID names, and whether
// one is known. names caches the answers of one deal, an unknown id as "".
func (s *Server) memberName(ctx context.Context, userID string, names map[string]string) (string, bool) {
	if name, ok := names[userID]; ok {
		return name, name != ""
	}
	name := s.personName(ctx, userID)
	names[userID] = name
	return name, name != ""
}

// memberAuthor is an item a store records under a member's user id, under
// "agent/<name>" for one an agent wrote, or under "tool/<name>" for one a
// tool wrote. An id that names no member shows no name rather than the id.
func (s *Server) memberAuthor(ctx context.Context, userID string, names map[string]string) contextDeckAuthor {
	if name, ok := strings.CutPrefix(userID, platauth.AgentIdentityPrefix); ok {
		return contextDeckAuthor{Kind: string(optypes.ActorAgent), Name: name, AgentAuthored: true}
	}
	if name, ok := platauth.ToolOfIdentity(userID); ok {
		// The server's own jobs file candidates under an identity no token
		// carries: no member issued them.
		return contextDeckAuthor{Kind: string(optypes.ActorTool), Name: name, AgentAuthored: true}
	}
	if userID == "" {
		return contextDeckAuthor{Kind: string(optypes.ActorPerson)}
	}
	name, _ := s.memberName(ctx, userID, names)
	return contextDeckAuthor{Kind: string(optypes.ActorPerson), Name: name, userID: userID}
}

// judge sets what a keep would record and which actions the card offers,
// from who wrote the item and who reads it. An agent's work is reviewed on
// the agent_authored basis, by the member who directed it as by anyone else,
// under every separation-of-duties policy: the member answers for the agent's
// work by keeping it. Another person's work is reviewed by a peer.
//
// An item the reviewer wrote by hand, or one no record names an author for, is
// kept as the separation-of-duties policy says, by a reviewer who decides the
// item. Under block it needs another person. Under off and warn the reviewer
// keeps it (self_warned, unknown_author), except where the keep is a change that
// needs a second person under every policy (secondPerson, waiting), and except
// with an API token. The owner of the workspace keeps it under every policy where
// no other member may decide it (solo_owner).
//
// A card whose decision is recorded in the log (suggests) offers its
// decisions to any reader who may write to the project: admission keeps a
// decision its reader may not make as a suggestion. Any other card offers
// them only to a reader who holds need where the card reaches.
//
// A term the server puts to a person is judged by what they may do about it
// (termDecider.may): reaches for one they decide, and suggests for a target
// term they may suggest a wording for. A suggestion is a wording, so such a
// card offers no reject. The reject of a voice rule changes the voice profile,
// so judgeDrop offers it.
func (card *contextDeckCard) judge(rv deckReviewer, need platauth.Permission, reaches, bound, suggests bool) {
	card.alone = sync.OnceValue(func() bool {
		return rv.solo || rv.alone != nil && rv.alone(func(other *termDecider) (bool, error) {
			if card.decidedBy == nil {
				return true, nil
			}
			return card.decidedBy(other, need)
		})
	})
	manages := rv.perms.Has(need) && reaches
	author := card.Author.judged()
	coAuthored, directedBy := card.Author.coAuthorship()
	if len(card.waiting) > 0 {
		// A keep approves a change a member sent for review. As for a
		// governed change-set, its sender is its author, and the approver
		// needs the review permission too.
		author = contextDeckAuthor{Kind: string(optypes.ActorPerson)}
		if slices.Contains(card.waitingBy, rv.userID) {
			author.userID = rv.userID
		} else if len(card.waitingBy) > 0 {
			author.userID = card.waitingBy[0]
		}
		coAuthored, directedBy = false, nil
		need |= reviewPermission
	}
	if card.governs {
		need |= reviewPermission
	}
	approves := len(card.waiting) > 0
	// Under block, agent or tool work whose directing member no record
	// names has nobody who answers for it. That holds for a scan the server
	// started on its own too: nobody can keep its candidates on its behalf.
	// A scan a member requested is directed by that member (scanWork).
	undirected := func() bool { return coAuthored && len(directedBy) == 0 && !card.alone() }
	card.selfReview = coAuthored && rv.userID != "" && slices.Contains(directedBy, rv.userID)
	card.decides = rv.perms.Has(need) && reaches && (!approves || rv.person)
	// withoutPeer is the basis of a keep that no peer is shown to make, and held
	// the one it has where the policy lets the reader decide their own work.
	withoutPeer := func(held contextop.ReviewBasis) contextop.ReviewBasis {
		switch {
		case card.alone():
			return contextop.BasisSoloOwner
		case rv.decidesOwn() && card.decides && !approves && !card.secondPerson:
			return held
		}
		return ""
	}
	switch {
	case rv.sod == platauth.SoDBlock && undirected():
		// No keep basis: the check fails closed (keep_refused
		// unknown_author).
	case card.selfReview && rv.sod != platauth.SoDOff && !card.alone():
		// In a team under a warn or block policy, the member who directed
		// the work reviews it first and a peer decides it: their keep is a
		// self-review, which moves the card to a peer.
		card.Basis = contextop.BasisSelfReview
	case coAuthored:
		card.Basis = contextop.BasisAgentAuthored
	case author.userID != "" && author.userID == rv.userID,
		author.userID == "" && rv.named(author.Name):
		card.OwnWork = true
		card.Basis = withoutPeer(contextop.BasisSelfWarned)
	case author.userID == "" && author.Name == "":
		// No record says who wrote the item, so no reviewer can be shown to
		// be someone other than its author.
		card.Basis = withoutPeer(contextop.BasisUnknownAuthor)
	default:
		card.Basis = contextop.BasisPeer
	}
	card.Actions = []string{}
	card.KeepRefused = ""
	card.Suggests = false
	// Turning a governed item down changes no rule in force, so it needs no
	// review permission.
	offered := card.decides || card.governs && manages || (suggests && rv.perms&admission.WritePermission != 0)
	if bound && offered {
		switch {
		case card.Basis == "" && card.OwnWork:
			card.KeepRefused = keepRefusedOwnWork
		case card.Basis == "":
			card.KeepRefused = keepRefusedUnknownAuthor
		case (approves || card.governs) && !card.decides:
			// A keep of a change that waits for review is its approval, and
			// a keep of a governed suggestion puts a governed rule in force:
			// a reader who may not decide either has nothing to keep.
			card.KeepRefused = keepRefusedNoPermission
		case card.Status == string(optypes.StatusContested):
			card.KeepRefused = keepRefusedContested
		default:
			card.Suggests = !card.decides
			card.Actions = append(card.Actions, deckActionKeep)
			// A self-review records that the member checked the work as it
			// stands; their own wording is a change a peer reviews.
			if card.editable() && card.Basis != contextop.BasisSelfReview {
				card.Actions = append(card.Actions, deckActionEdit)
			}
		}
		if card.Kind != deckKindVoiceRule && (manages || card.Kind != deckKindTermTranslation) {
			card.Actions = append(card.Actions, deckActionReject)
		}
	} else if bound {
		card.KeepRefused = keepRefusedNoPermission
	}
	card.Actions = append(card.Actions, deckActionLater)
}

// contextDeckLapse is why the answer to a rule takes no effect any more.
type contextDeckLapse struct {
	// By is the name of the member whose answer it was, empty for one who has
	// none.
	By string `json:"by,omitempty"`
	// Why is rights (the member may no longer decide about it), token (they used
	// an API token that may not, or is no longer valid), terms (the terms say to
	// write the word that the rule avoids) or dates (the terms cannot hold the
	// rule's dates). See workspace.Lapse.
	Why string `json:"why"`
}

// Why a card offers no keep (contextDeckCard.KeepRefused).
const (
	// keepRefusedOwnWork: the reader wrote the item and may not keep their own,
	// so another person keeps it.
	keepRefusedOwnWork = "own_work"
	// keepRefusedUnknownAuthor: no record names who wrote the item, and the
	// reader may not keep one they may have written.
	keepRefusedUnknownAuthor = "unknown_author"
	// keepRefusedNoPermission: the reader may not decide the item where it
	// applies.
	keepRefusedNoPermission = "no_permission"
	// keepRefusedSuggested: the reader suggested a wording for the item, and
	// somebody who may decide it does so next.
	keepRefusedSuggested = "suggested"
	// keepRefusedContested: people disagree about the item, and the
	// disagreement is settled before anyone keeps it.
	keepRefusedContested = "contested"
	// keepRefusedOtherProject: the item would write over a term of a project
	// other than the card's.
	keepRefusedOtherProject = "other_project"
	// keepRefusedElsewhere: the terms also apply where the reader does not
	// manage terms.
	keepRefusedElsewhere = "elsewhere"
	// keepRefusedNoChange: the terms already read as the item would leave them.
	keepRefusedNoChange = "no_change"
	// keepRefusedDates: the rule holds in years that the terms cannot keep, so
	// nobody can put it in force. A push refuses such a rule.
	keepRefusedDates = "dates"
)

// editable reports whether a keep of the card may carry the reviewer's own
// wording: a proposed target term, or a suggested term rule's replacement,
// which the keep records as an edit of the rule (rulesview.EditSubject).
func (card *contextDeckCard) editable() bool {
	switch card.Kind {
	case deckKindTermTranslation:
		return true
	case deckKindTermRule:
		return card.Status == string(optypes.StatusSuggested) && card.Term != nil && card.Term.Replacement != ""
	}
	return false
}

// pendingContext deals the project's context items no attestation covers at
// their current revision, in deck order.
func (s *Server) pendingContext(ctx context.Context, src deckSource, rv deckReviewer) ([]contextDeckCard, error) {
	cards, err := s.contextItems(ctx, src, rv)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(cards, func(c contextDeckCard) bool { return c.Reviewed || c.awaitsPeer }), nil
}

// contextItems deals every context item of the project, reviewed or not, in
// deck order, each with the bulk operation that brought it in. A bulk
// operation (contextop.Record.Bulk) is never a card of its own: the concepts
// and voice rules it carried are, one by one. A note of where terms came from
// asks nothing, and what the same author suggested again is one card with the
// first.
//
// Dealing is traced as one span.
func (s *Server) contextItems(ctx context.Context, src deckSource, rv deckReviewer) (cards []contextDeckCard, err error) {
	ctx, span := coreobserve.Start(ctx, "context.deck", "context deck: deal cards")
	defer func() {
		span.SetAttr("cards", strconv.Itoa(len(cards)))
		span.End(err)
	}()
	bound := src.key != ""
	names := map[string]string{}
	var bulk []contextop.Record
	byID := make(map[string]contextop.Record, len(src.records))
	for _, r := range src.records {
		byID[r.ID] = r
	}
	asked := src.asked()
	// subjects is what each card is about, and waits what waits for review to
	// settle each that a change settles.
	var subjects []optypes.SubjectKind
	var unwritable []bool
	var waits, senders [][]string

	for _, r := range src.records {
		if !r.Kind.Bears() || !r.Status.Answers() {
			continue
		}
		if r.Project != src.key && r.Scope.Level != contextop.LevelWorkspace {
			continue
		}
		if r.Bulk() {
			bulk = append(bulk, r)
			continue
		}
		if r.Provenance() || asked.Hides(r.ID) {
			continue
		}
		r, _ = rulesview.AsAsked(r, projectSourceLocale(src.project))
		card := contextDeckCard{
			Item:     contextop.ItemRef{Kind: contextop.ItemOp, ID: r.ID},
			Revision: r.Revision,
			Status:   string(r.Status),
			Author:   s.recordAuthor(ctx, r, src, names),
			At:       r.At,
			Where: contextDeckWhere{
				Level: string(cmp.Or(r.Scope.Level, contextop.LevelProject)), Coordinates: r.Scope.Coordinates,
				ValidFrom: r.Scope.ValidFrom, ValidTo: r.Scope.ValidTo,
			},
		}
		switch r.Subject.Kind {
		case optypes.SubjectTerm:
			rule, ok := r.Subject.Rule()
			if !ok {
				continue
			}
			card.Kind = deckKindTermRule
			card.Term = &contextDeckTermRule{Term: rule.Term, Replacement: rule.Replacement, Forms: rule.Forms}
			if r.Established {
				card.Term.WordForms = rule.WordForms
			}
			card.Text = r.Subject.Text
			if r.Subject.Entry != nil {
				// The fields of a term rule have no place for its standing or
				// its language, so the card states the rule in its text, which
				// every client shows.
				card.Term, card.Text = nil, strings.TrimSpace(rulesview.Sentence(r.Subject)+" "+r.Subject.Text)
			}
			card.Flags = termRuleFlags(rule)
			if rule.DoNotTranslate {
				card.Language = string(src.project.DefaultSourceLanguage)
			}
		case optypes.SubjectNote:
			card.Kind = deckKindNote
			card.Text = r.Subject.Text
		default:
			continue
		}
		if lapse, ok := src.lapsed[r.ID]; ok && r.Status == optypes.StatusSuggested {
			name, _ := s.memberName(ctx, lapse.By, names)
			card.Lapsed = &contextDeckLapse{By: name, Why: lapse.Why}
		}
		card.waiting, card.waitingBy = src.waitingForAny(asked.IDs(r.ID))
		cards = append(cards, card)
		subjects = append(subjects, r.Subject.Kind)
		unwritable = append(unwritable, admission.ScopeWritable(r.Scope) != nil)
		if len(card.waiting) > 0 {
			waits, senders = append(waits, card.waiting), append(senders, card.waitingBy)
		}
	}
	approves, err := s.mayApprove(ctx, nil, src.project.ID, src.key, rv.terms, waits...)
	if err != nil {
		return nil, err
	}
	alone := s.approvesAlone(ctx, src, rv, waits, senders)
	for i := range cards {
		by, reaches := rv, rv.reach.Unconstrained() || rv.reach.Reaches(cards[i].Where.Coordinates)
		if len(cards[i].waiting) > 0 {
			// A keep of the card approves the change that waits.
			by.solo, by.alone = alone[0], nil
			reaches, unwritable[i] = approves[0].May, approves[0].Unwritable
			alone, approves = alone[1:], approves[1:]
		}
		at := cards[i].Where.Coordinates
		cards[i].decidedBy = decidedIn(src.project.ID, func(_ *termDecider, p principal.Principal) (bool, error) {
			return p.Coordinates.Unconstrained() || p.Coordinates.Reaches(at), nil
		})
		// A keep by a reader who does not manage terms is a suggestion, and puts
		// no rule in force.
		cards[i].governs = subjects[i] == optypes.SubjectTerm && rv.perms.Has(platauth.PermManageTerms)
		// A rule that is in force already changes nothing when it is kept.
		cards[i].secondPerson = subjects[i] == optypes.SubjectTerm && cards[i].Status == string(optypes.StatusSuggested)
		cards[i].judge(by, governingPermission(subjects[i]), reaches, bound, true)
		if unwritable[i] {
			cards[i].Actions = slices.DeleteFunc(cards[i].Actions, func(action string) bool {
				return action == deckActionKeep || action == deckActionEdit
			})
			cards[i].KeepRefused = keepRefusedDates
		}
	}

	if err := s.dealApprovals(ctx, src, cards); err != nil {
		return nil, err
	}

	origins := s.deckOrigins(ctx, bulk, src, names)

	concepts, translations, err := s.conceptCards(ctx, src, rv.userID, origins, names)
	if err != nil {
		return nil, err
	}
	voice, err := s.voiceRuleCards(ctx, src, bulk, origins, names)
	if err != nil {
		return nil, err
	}
	var unnamedVoice []contextDeckCard
	for _, c := range voice {
		if !c.Author.unnamed() {
			c.Pattern = nil
		}
		unnamedVoice = append(unnamedVoice, c)
	}
	byVoice, err := s.voiceImporters(ctx, src, unnamedVoice)
	if err != nil {
		return nil, err
	}
	if err := s.scanWork(ctx, src, concepts); err != nil {
		return nil, err
	}
	for i := range concepts {
		if concepts[i].Origin == nil {
			concepts[i].Origin = conceptOrigin(origins, concepts[i].At)
		}
		reaches := rv.reach.Unconstrained()
		concepts[i].decidedBy = decidedIn(src.project.ID, reachesEverywhere)
		if concepts[i].Proposed {
			concepts[i].decidedBy, concepts[i].governs = decidesTerm(ctx, src.project, concepts[i].concept), true
			concepts[i].secondPerson = termcandidate.ChangesRule(concepts[i].concept, src.project.DefaultSourceLanguage)
			if concepts[i].may, err = rv.terms.may(ctx, src.project.ID, src.project.DefaultSourceLanguage, concepts[i].concept); err != nil {
				return nil, err
			}
			reaches = concepts[i].may == termDecides
		}
		concepts[i].judge(rv, platauth.PermManageTerms, reaches, bound, false)
	}
	cards = append(cards, concepts...)
	translations = slices.DeleteFunc(translations, func(tr contextDeckCard) bool { return !rv.mayReviewLanguage(tr.Language) })
	if translations, err = s.withoutSuggested(ctx, src, rv, translations); err != nil {
		return nil, err
	}
	for _, tr := range translations {
		if tr.may, err = rv.terms.may(ctx, src.project.ID, src.project.DefaultSourceLanguage, tr.concept); err != nil {
			return nil, err
		}
		tr.decidedBy = decidesTerm(ctx, src.project, tr.concept)
		tr.judgeTranslation(rv, bound)
		cards = append(cards, tr)
	}

	var mayDrop string
	if bound && len(voice) > 0 {
		if mayDrop, err = rv.voiceDropRight(ctx, src.project.ID); err != nil {
			return nil, err
		}
	}
	for i := range voice {
		if by, ok := byVoice[i]; ok && voice[i].Author.unnamed() && voice[i].Pattern != nil {
			if o, author, ok := s.credit(ctx, origins, by, []string{voice[i].Pattern.Regex}, names); ok {
				voice[i].Author = author
				if o != nil {
					voice[i].Origin = o
				}
			}
		}
		if voice[i].Origin == nil {
			voice[i].Origin = voiceOrigin(origins, voice[i])
		}
		voice[i].decidedBy = decidedIn(src.project.ID, reachesEverywhere)
		voice[i].judge(rv, platauth.PermManageVoice, rv.reach.Unconstrained(), bound, false)
		voice[i].judgeDrop(mayDrop, bound)
	}
	cards = append(cards, voice...)

	if err := s.placeCards(ctx, src, cards); err != nil {
		return nil, err
	}
	reviews := contextop.Reviews(src.records)
	selfReviews := contextop.SelfReviews(src.records)
	if err := s.settlesAlone(ctx, src, rv, cards, reviews); err != nil {
		return nil, err
	}
	for i := range cards {
		review := reviews[cards[i].Item]
		if cards[i].Lapsed != nil {
			// It came with the answer that takes no effect any more.
			review = nil
		}
		if cards[i].Reviewed = cards[i].Reviewed || review.Current(cards[i].Revision); cards[i].Reviewed {
			continue
		}
		cards[i].Review = review
		if sr := selfReviews[cards[i].Item]; sr.Current(cards[i].Revision) {
			cards[i].SelfReview = &contextDeckSelfReview{By: sr.By.Name, At: sr.At}
			cards[i].awaitsPeer = cards[i].Basis == contextop.BasisSelfReview && src.recorded(rv, sr)
		}
	}
	slices.SortStableFunc(cards, func(a, b contextDeckCard) int {
		return cmp.Or(
			cmp.Compare(contextDeckRank(a), contextDeckRank(b)),
			cmp.Compare(b.reachBlocks(), a.reachBlocks()),
			a.At.Compare(b.At),
			strings.Compare(a.Item.ID, b.Item.ID),
		)
	})
	return followConcepts(cards), nil
}

// bulkRecords are the bulk operations of the project's ledger.
func bulkRecords(src deckSource) []contextop.Record {
	var out []contextop.Record
	for _, r := range src.records {
		if r.Kind.Bears() && r.Status.Answers() && r.Bulk() &&
			(r.Project == src.key || r.Scope.Level == contextop.LevelWorkspace) {
			out = append(out, r)
		}
	}
	return out
}

// deckOrigins reads the bulk operations of the project's ledger as origins,
// oldest first.
func (s *Server) deckOrigins(ctx context.Context, bulk []contextop.Record, deck deckSource, names map[string]string) []*contextDeckOrigin {
	out := make([]*contextDeckOrigin, 0, len(bulk))
	for _, r := range bulk {
		if src, ok := r.ImportOf(); ok && src.Attributes {
			// It read nothing in, so it brought no item.
			continue
		}
		o := &contextDeckOrigin{
			ID: r.ID, Short: contextop.ShortID(r.ID), At: r.At,
			Author: s.recordAuthor(ctx, r, deck, names),
			Note:   originNote(r),
		}
		if src, ok := r.ImportOf(); ok {
			o.Kind, o.Source, o.Path, o.Count = originKindImport, src.Source, src.Path, src.Count
			o.imported = &src
		} else {
			o.Kind, o.Profile = originKindVoiceEdit, voiceWriteProfile(r)
			if r.Voice != nil {
				o.Count = len(r.Voice.Changes) + r.Voice.Omitted
			}
		}
		out = append(out, o)
	}
	slices.SortStableFunc(out, func(a, b *contextDeckOrigin) int { return a.At.Compare(b.At) })
	return out
}

// originNote is what the person said about an operation, without the agent
// host the author already carries.
func originNote(r contextop.Record) string {
	note, _ := r.Said()
	return note
}

// voiceWriteProfile is the voice profile a whole-profile write names: its
// VoiceEdit's, or the word after "voice profile " in the note of a write
// recorded without one.
func voiceWriteProfile(r contextop.Record) string {
	if r.Voice != nil {
		return r.Voice.Profile
	}
	rest, _ := strings.CutPrefix(r.Subject.Text, "voice profile ")
	name, _, _ := strings.Cut(rest, " ")
	return strings.TrimSuffix(name, ":")
}

// latestOrigin is the latest origin match accepts that was recorded at or
// before at, or the latest it accepts at all when none was or at is unknown.
// A store stamps an item when the item reached it, which is after the
// operation that carried it was recorded on the machine that ran it.
func latestOrigin(origins []*contextDeckOrigin, at time.Time, match func(*contextDeckOrigin) bool) *contextDeckOrigin {
	var before, last *contextDeckOrigin
	for _, o := range origins {
		if !match(o) {
			continue
		}
		last = o
		if !at.IsZero() && !o.At.After(at) {
			before = o
		}
	}
	if before != nil {
		return before
	}
	return last
}

// conceptOrigin is the terms import that brought a concept in.
func conceptOrigin(origins []*contextDeckOrigin, at time.Time) *contextDeckOrigin {
	return latestOrigin(origins, at, func(o *contextDeckOrigin) bool {
		return o.Kind == originKindImport && o.Source == contextop.ImportTerms
	})
}

// voiceOrigin is the voice import or whole-profile write that last changed
// the profile a voice rule belongs to.
func voiceOrigin(origins []*contextDeckOrigin, card contextDeckCard) *contextDeckOrigin {
	if card.Pattern == nil {
		return nil
	}
	return latestOrigin(origins, card.At, func(o *contextDeckOrigin) bool {
		switch o.Kind {
		case originKindVoiceEdit:
			return sameProfile(o.Profile, card.Item.Profile, card.Pattern.Profile)
		case originKindImport:
			return o.Source == contextop.ImportVoice && strings.Contains(voicewrite.ProfileSlug(o.Path), voicewrite.ProfileSlug(card.Pattern.Profile))
		}
		return false
	})
}

// sameProfile reports whether the profile a ledger operation names is the
// one the server holds as id and name. A checkout names a profile by its own
// id, which is the profile's name spelled as a slug.
func sameProfile(named, id, name string) bool {
	return voicewrite.SameProfile(named, id, name)
}

// termRuleFlags are the badges a term rule shows.
func termRuleFlags(rule coreprofile.TermRule) []string {
	var flags []string
	if rule.Advisory {
		flags = append(flags, "advisory")
	} else {
		flags = append(flags, "fails")
	}
	if rule.Competitor {
		flags = append(flags, "competitor")
	}
	if rule.DoNotTranslate {
		flags = append(flags, "do_not_translate")
	}
	return flags
}

// conceptCards are the cards of the concepts the workspace's terms store
// holds for the project: those of the whole workspace and the project's own.
// A concept's revision is its latest revision in the knowledge store, or the
// time it was last written when it has none: what a review attests. Its
// base revision is the concept's revision in the terms store, which a
// decision that writes the concept acts at, so any write since the deal
// refuses it as stale. The base revisions are read before the content, so a
// write landing between the two leaves a card whose base is older than what
// it shows, which the decision then refuses. The second list is the cards of
// the target terms proposed for those concepts (translationCards).
func (s *Server) conceptCards(ctx context.Context, src deckSource, reader string, origins []*contextDeckOrigin, names map[string]string) ([]contextDeckCard, []contextDeckCard, error) {
	if s.wsStores == nil || src.wsSlug == "" {
		return nil, nil, nil
	}
	tb, err := s.wsStores.getTerms(ctx, src.wsSlug)
	if err != nil || tb == nil {
		return nil, nil, nil //nolint:nilerr // a workspace with no terms store has no concept cards
	}
	listed, err := tb.Concepts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the terms store: %w", err)
	}
	ids := make([]string, len(listed))
	for i, cp := range listed {
		ids[i] = cp.ID
	}
	revs, err := tb.ConceptRevisions(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("read the terms store: %w", err)
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the terms store: %w", err)
	}
	latest := map[string]*knowledge.ConceptRevision{}
	if s.KnowledgeStore != nil && src.wsID != "" {
		if latest, err = s.KnowledgeStore.LatestRevisions(ctx, src.wsID); err != nil {
			return nil, nil, err
		}
	}
	writers, err := s.conceptWriters(ctx, src)
	if err != nil {
		return nil, nil, err
	}
	mergedBy, err := s.mergedWriters(ctx, src.wsID, concepts, latest, writers, names)
	if err != nil {
		return nil, nil, err
	}
	proposed, err := s.TermProposals.In(ctx, src.wsID)
	if err != nil {
		return nil, nil, err
	}
	source := src.project.DefaultSourceLanguage
	out := make([]contextDeckCard, 0, len(concepts))
	var translations []contextDeckCard
	for _, cp := range concepts {
		rev, held := revs[cp.ID]
		if !termscope.AppliesIn(cp, src.project.ID) || !held {
			// A concept created after the revisions were read waits for
			// the next deal.
			continue
		}
		card := contextDeckCard{
			Item:         contextop.ItemRef{Kind: contextop.ItemConcept, ID: cp.ID},
			BaseRevision: rev,
			Kind:         deckKindConcept,
			Text:         cp.Definition,
			Language:     string(source),
			Where:        contextDeckWhere{Level: string(contextop.LevelWorkspace), Coordinates: cp.Coordinates()},
			At:           cp.CreatedAt,
		}
		if !termscope.Workspace(cp) {
			card.Where.Level = string(contextop.LevelProject)
		}
		card.concept = cp
		card.Proposed = termcandidate.IsCandidate(cp, source)
		if rule, profileID, ok := termcandidate.ClaimedRule(cp, source); ok && card.Proposed {
			card.claimedRule = &proposedRule{rule: rule, profileID: profileID}
		}
		if reach, ok := termcandidate.ReachOf(cp); ok {
			card.Reach = &contextDeckReach{Blocks: reach.Blocks, Collections: []contextDeckCollectionReach{}}
			for _, cc := range reach.Collections {
				card.Reach.Collections = append(card.Reach.Collections, contextDeckCollectionReach{Name: cc.Name, Blocks: cc.Blocks})
			}
		}
		card.Terms = conceptTerms(cp, source)
		if cp.Advisory {
			card.Flags = append(card.Flags, "advisory")
		} else {
			card.Flags = append(card.Flags, "fails")
		}
		if cp.DoNotTranslate {
			card.Flags = append(card.Flags, "do_not_translate")
		}
		if slices.ContainsFunc(cp.Terms, func(t termtypes.Term) bool { return t.CompetitorTerm }) {
			card.Flags = append(card.Flags, "competitor")
		}
		if merged := latest[cp.ID]; merged != nil {
			card.Revision = mergedRevision(merged)
			card.At = merged.CreatedAt
		} else {
			card.Revision = writtenRevision(cp)
		}
		card.Author = contextDeckAuthor{Kind: string(optypes.ActorPerson)}
		writer, written := writers.of[cp.ID]
		if before, ok := writers.settledBy(cp); ok {
			// What is left to ask about is the concept without the rules.
			if card.Reviewed = before.ID == ""; !card.Reviewed && latest[cp.ID] == nil {
				card.Revision = writtenRevision(before)
			}
		}
		card.stands, card.runs = cp, writers.runs(cp.ID)
		if author, ok := mergedBy[cp.ID]; ok {
			card.Author = author
		} else if written && !writer.filed {
			if origin, author, ok := s.credit(ctx, origins, writer.by, conceptKeys(card), names); ok {
				card.Author, card.Origin = author, origin
			}
		} else if by := cp.Properties[termcandidate.PropProposedBy]; platstore.Filer(by) && !writers.unknown(cp.ID) {
			// Only the server wrote it, or no write in the log put it. The
			// scan and the corrections loop file candidates on the server's
			// account, so the person who keeps one reviews a tool's work. The
			// property never names a member.
			//
			// The members who requested the scan, or whose corrections
			// produced the rule, direct the work when the log shows the filer
			// alone wrote it (scanWork).
			card.Author = s.memberAuthor(ctx, by, names)
			card.scanConcept = cp.ID
			card.scanRequesters = termcandidate.RequestedBy(cp)
		}
		out = append(out, card)
		waiting, err := s.translationCards(ctx, cp, proposed.Waiting(cp, source), card, source, reader, names)
		if err != nil {
			return nil, nil, err
		}
		translations = append(translations, waiting...)
	}
	return out, translations, nil
}

// conceptTerms lists a concept's terms with the source language first.
func conceptTerms(cp termtypes.Concept, source model.LocaleID) []contextDeckConceptTerm {
	ts := slices.Clone(cp.Terms)
	slices.SortStableFunc(ts, func(a, b termtypes.Term) int {
		as, bs := sameLanguage(a.Locale, source), sameLanguage(b.Locale, source)
		switch {
		case as && !bs:
			return -1
		case bs && !as:
			return 1
		}
		return strings.Compare(string(a.Locale), string(b.Locale))
	})
	out := make([]contextDeckConceptTerm, len(ts))
	for i, t := range ts {
		out[i] = contextDeckConceptTerm{
			Text: t.Text, Locale: string(t.Locale), Status: string(t.Status),
			Competitor: t.CompetitorTerm, Forms: t.Forms, Validity: sqlterms.StoredValidity(t.Validity),
		}
	}
	return out
}

// sameLanguage reports whether two locales name one language, ignoring the
// region: en-GB is English.
func sameLanguage(a, b model.LocaleID) bool {
	primary := func(l model.LocaleID) string {
		lang, _, _ := strings.Cut(strings.ReplaceAll(string(l), "_", "-"), "-")
		return strings.ToLower(lang)
	}
	return primary(a) != "" && primary(a) == primary(b)
}

// voiceRuleCards are the cards of the pattern rules of every voice profile
// bound in the project at its source language: the one the project resolves
// to, and each one a collection binds. A recipe that binds a voice per
// collection binds none on the project itself, so reading the project's
// binding alone deals no voice rule at all. A pattern rule has no id of its
// own. Its id is a digest of its list and its regular expression, and its
// revision a digest of the whole rule. Editing what a rule says is a new
// revision of it; editing what it matches is a new rule. The author is
// whoever made the latest write the ledger records that added the rule as it
// reads now (voiceEditHistory.introduced); a rule no recorded write added names
// no author.
func (s *Server) voiceRuleCards(ctx context.Context, src deckSource, bulk []contextop.Record, origins []*contextDeckOrigin, names map[string]string) ([]contextDeckCard, error) {
	profiles, err := s.boundVoiceProfiles(ctx, src)
	if err != nil || len(profiles) == 0 {
		return nil, err
	}
	packed, err := s.packedVoices(ctx, src)
	if err != nil {
		return nil, err
	}
	var out []contextDeckCard
	for _, profile := range profiles {
		steps := voiceEditSteps(bulk, profile)
		for _, card := range profileRuleCards(src, profile) {
			card.DropRefused = voiceDropRefusal(card, profile, packed)
			if step := steps.introduced(card.Pattern.List, card.Revision, src.memberOf); step != nil {
				// The ledger is the only record of who made each voice edit,
				// an agent host included.
				card.Author = s.recordAuthor(ctx, step.rec, src, names)
				card.At = step.rec.At
				card.Origin = originByID(origins, step.rec.ID)
			}
			out = append(out, card)
		}
	}
	return out, nil
}

// voiceEditStep is one whole-profile write the ledger records, with the
// pattern rules the profile held before and after it, keyed by list and
// revision.
type voiceEditStep struct {
	rec    contextop.Record
	before map[[2]string]bool
	after  map[[2]string]bool
}

// voiceEditHistory is a profile's ledger writes, oldest first.
type voiceEditHistory []voiceEditStep

// voiceEditSteps reads the ledger's writes of profile. A write's after-state
// is the next write's before-state, and the last write's is the profile as
// stored.
func voiceEditSteps(bulk []contextop.Record, profile *coreprofile.VoiceProfile) voiceEditHistory {
	var steps voiceEditHistory
	for _, r := range bulk {
		if r.Voice == nil || !sameProfile(r.Voice.Profile, profile.ID, profile.Name) {
			continue
		}
		step := voiceEditStep{rec: r, before: map[[2]string]bool{}}
		if r.Voice.Previous != "" {
			prev, err := coreprofile.LoadProfileYAML(strings.NewReader(r.Voice.Previous))
			if err != nil {
				continue
			}
			step.before = patternKeys(prev)
		}
		steps = append(steps, step)
	}
	slices.SortStableFunc(steps, func(a, b voiceEditStep) int { return a.rec.At.Compare(b.rec.At) })
	for i := range steps {
		if i+1 < len(steps) {
			steps[i].after = steps[i+1].before
		} else {
			steps[i].after = patternKeys(profile)
		}
	}
	return steps
}

// introduced is the latest write that added the rule at revision rev, or nil
// when no write the ledger records did. A member who puts a rule back that they
// took out themselves is not its author: the write before counts. memberOf is
// the member who made a write, or empty.
func (h voiceEditHistory) introduced(list, rev string, memberOf func(op string) string) *voiceEditStep {
	key := [2]string{list, rev}
	putBack := ""
	var added *voiceEditStep
	for i := len(h) - 1; i >= 0; i-- {
		had, has := h[i].before[key], h[i].after[key]
		switch {
		case has && !had && added == nil:
			added, putBack = &h[i], memberOf(h[i].rec.ID)
		case had && !has && added != nil:
			if putBack == "" || memberOf(h[i].rec.ID) != putBack {
				return added
			}
			added = nil
		}
	}
	return added
}

// patternKeys are a profile's pattern rules keyed by list and revision.
func patternKeys(p *coreprofile.VoiceProfile) map[[2]string]bool {
	out := map[[2]string]bool{}
	for list, patterns := range patternLists(p) {
		for _, pat := range patterns {
			_, rev := patternIdentity(list, pat)
			out[[2]string{list, rev}] = true
		}
	}
	return out
}

// patternLists are a profile's pattern rules by list.
func patternLists(p *coreprofile.VoiceProfile) map[string][]coreprofile.Pattern {
	return map[string][]coreprofile.Pattern{deckListProhibited: p.Style.ProhibitedPatterns, deckListRequired: p.Style.RequiredPatterns}
}

// originByID is the origin of the operation id names, or nil.
func originByID(origins []*contextDeckOrigin, id string) *contextDeckOrigin {
	for _, o := range origins {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// boundVoiceProfiles are the voice profiles bound in the project, resolved at
// its source language: the project's own first, then each collection's, each
// profile once. A binding whose voice cannot be used (voicescope.LeftOut) binds
// none here. A voice that could not be read is a jobs.ContextUnreadError, since a
// list without it would say that the project does not follow it.
func (s *Server) boundVoiceProfiles(ctx context.Context, src deckSource) ([]*coreprofile.VoiceProfile, error) {
	if s.VoiceStore == nil || s.ContentStore == nil {
		return nil, nil
	}
	var wd voicescope.WorkspaceDefault
	if s.AuthStore != nil {
		wd = &mcpWorkspaceDefaultAdapter{auth: s.AuthStore}
	}
	scope := voicescope.Scope{
		WorkspaceID: src.project.WorkspaceID, ProjectID: src.project.ID, Stream: reviewInboxStream,
		Project: src.project, Locale: src.project.DefaultSourceLanguage,
	}
	scopes := []voicescope.Scope{scope}
	cols, err := s.ContentStore.ListCollections(ctx, src.project.ID, reviewInboxStream)
	if err != nil {
		return nil, &jobs.ContextUnreadError{Part: "the project's collections", Project: src.project.Name, Err: err}
	}
	for _, col := range cols {
		if col.ConnectorConfig[coreprofile.PropertyProfileID] == "" {
			continue
		}
		at := scope
		at.CollectionID, at.Collection = col.ID, col
		scopes = append(scopes, at)
	}
	seen := map[string]bool{}
	var out []*coreprofile.VoiceProfile
	for _, sc := range scopes {
		profile, err := voicescope.Resolve(ctx, s.ContentStore, wd, s.VoiceStore, sc)
		if err != nil && voicescope.LeftOut(err, "") == "" {
			collection := ""
			if sc.Collection != nil {
				collection = sc.Collection.Name
			}
			return nil, &jobs.ContextUnreadError{Part: voicescope.Named(err, collection), Project: src.project.Name, Err: err}
		}
		if err != nil || profile == nil || seen[profile.ID] {
			continue
		}
		seen[profile.ID] = true
		out = append(out, profile)
	}
	return out, nil
}

// profileRuleCards are the cards of one voice profile's pattern rules.
func profileRuleCards(src deckSource, profile *coreprofile.VoiceProfile) []contextDeckCard {
	var out []contextDeckCard
	add := func(list string, patterns []coreprofile.Pattern) {
		for _, p := range patterns {
			id, rev := patternIdentity(list, p)
			card := contextDeckCard{
				Item:     contextop.ItemRef{Kind: contextop.ItemVoiceRule, ID: id, Profile: profile.ID},
				Kind:     deckKindVoiceRule,
				Revision: rev,
				Language: string(src.project.DefaultSourceLanguage),
				Where:    contextDeckWhere{Level: string(contextop.LevelProject)},
				Pattern: &contextDeckPattern{
					List: list, Regex: p.Regex, Description: p.Description, Profile: profile.Name,
					Words: coreprofile.PatternWords(p.Regex),
				},
			}
			if p.Scope != "" {
				card.Where.Coordinates = map[string]string{"text": p.Scope}
			}
			if p.Rate != nil {
				card.Pattern.Rate = fmt.Sprintf("%d/%d", p.Rate.Max, p.Rate.Per)
				card.Flags = append(card.Flags, "rate")
			}
			if p.Failing() {
				card.Flags = append(card.Flags, "fails")
			} else {
				card.Flags = append(card.Flags, "advisory")
			}
			// The author is the ledger's to say (voiceRuleCards); a rule no
			// recorded write added names none.
			card.Author = contextDeckAuthor{Kind: string(optypes.ActorPerson)}
			card.At = profile.UpdatedAt
			out = append(out, card)
		}
	}
	add(deckListProhibited, profile.Style.ProhibitedPatterns)
	add(deckListRequired, profile.Style.RequiredPatterns)
	return out
}

// patternIdentity is a pattern rule's id and revision.
func patternIdentity(list string, p coreprofile.Pattern) (id, rev string) {
	idSum := sha256.Sum256([]byte(partjoin.NUL(list, p.Regex)))
	body, _ := json.Marshal(p)
	revSum := sha256.Sum256([]byte(partjoin.NUL(list, string(body))))
	return hex.EncodeToString(idSum[:8]), hex.EncodeToString(revSum[:8])
}

// placeCards says on each card that applies to a part of the project which part
// that is. The files are read when the first card needs them. A voice rule goes
// by the kind of text it reads, which no file's place answers.
func (s *Server) placeCards(ctx context.Context, src deckSource, cards []contextDeckCard) error {
	var st *decideState
	said := map[string]*rulesview.Where{}
	for i := range cards {
		where := &cards[i].Where
		if cards[i].Item.Kind == contextop.ItemVoiceRule || where.Level != string(contextop.LevelProject) || len(where.Coordinates) == 0 {
			continue
		}
		key, err := json.Marshal(where.Coordinates)
		if err != nil {
			return err
		}
		if said[string(key)] == nil {
			if st == nil {
				st = &decideState{project: src.project, stream: "main"}
				if err := st.readPlaces(ctx, s.ContentStore); err != nil {
					return fmt.Errorf("read where the project's files sit: %w", err)
				}
			}
			in := st.places.Where(contextop.Scope{Level: contextop.LevelProject, Coordinates: where.Coordinates})
			said[string(key)] = &in
		}
		where.In = said[string(key)]
	}
	return nil
}

// findCard is the card naming item, and whether the deck holds one.
func findCard(cards []contextDeckCard, item contextop.ItemRef) (contextDeckCard, bool) {
	for _, c := range cards {
		if c.Item == item {
			return c, true
		}
	}
	return contextDeckCard{}, false
}
