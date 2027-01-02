package connector

import (
	"context"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// PushOptions configures a push operation from a source system to Bowrain.
type PushOptions struct {
	Paths  []string // Specific file paths to push (empty = all)
	Force  bool     // Push all blocks, ignoring sync cache
	DryRun bool     // Report what would be pushed without sending
	// Waiting, when set, is called once with the push's id when the venue
	// has taken the push and is still applying it a few seconds later. The
	// push then keeps waiting for it.
	Waiting func(pushID string)
	// Until, when set, ends the wait for the venue at that time: the push
	// then answers with what it knows, IngestQueued for one the venue is
	// still applying. Without it the push waits as long as it has reason to.
	Until time.Time
}

// PullOptions configures a pull operation from Bowrain to a source system.
type PullOptions struct {
	Locales []model.LocaleID // Target locales to pull (empty = all)
	Force   bool             // Overwrite local changes
	DryRun  bool             // Report what would be pulled without writing
	// LastKnown is the file the last known translations are kept in. Empty
	// keeps them in the checkout's sync state. A build names a file its CI
	// caches, so a runner that starts empty still has the last pull's.
	LastKnown string
	// At names a release tag to pull at: the translations the tag holds, as
	// they stood when it was made, rather than the live ones. A pull at a tag
	// reads the tag from its start and neither reads nor moves the checkout's
	// position in the stream.
	At string
	// Bundle names a published bundle to pull from rather than the server:
	// the URL or path of a bundle pointer or manifest (host/venue/bundle). A
	// pull from a bundle reads nothing from the server, and neither reads
	// nor moves the checkout's position in the stream.
	Bundle string
	// Collections limits the pull to the files of the collections the recipe
	// declares under these names. Empty pulls every collection. A pull that
	// names collections writes only their files, and it does not move the
	// checkout's position in the stream or change the translations it keeps
	// for the next pull, so a later pull of every collection still writes the
	// others.
	Collections []string
}

// Levels a pull reports in PullResult.Level, in the order a build uses them.
const (
	// LevelLive is the server's translations, read on this pull.
	LevelLive = "live"
	// LevelPinned is the translations a release tag holds (PullOptions.At),
	// read on this pull.
	LevelPinned = "pinned"
	// LevelBundle is the translations a published bundle holds
	// (PullOptions.Bundle), read on this pull.
	LevelBundle = "bundle"
	// LevelLastKnown is the translations of the last pull that reached the
	// server: this pull could not reach it.
	LevelLastKnown = "last-known"
	// LevelSource is no translations: the server could not be reached and
	// no pull had recorded any, so every file keeps what it held.
	LevelSource = "source"
)

// PushedTranslations says what a push did with the translations the project's
// files hold for texts the venue had no translation of, and with those that
// somebody corrected in the files. A file that holds the source beside its
// translations sends them with the texts, and is not counted.
type PushedTranslations struct {
	// Sent counts the translations the venue took, by language. On a dry run
	// it counts what a push would send, and while the venue has not said what
	// it took, what the push carried.
	Sent map[string]int `json:"sent,omitempty"`
	// Corrected counts the corrections that took the place of the venue's
	// translation, by language, under the same conditions as Sent.
	Corrected map[string]int `json:"corrected,omitempty"`
	// Kept counts the corrections that the venue did not take, by language,
	// because somebody had changed or approved its translation. The files keep
	// them.
	Kept map[string]int `json:"kept,omitempty"`
	// Refused counts, by language, the ones the member who pushes may not
	// write.
	Refused map[string]int `json:"refused,omitempty"`
	// UnpairedFiles names the translated files with a translation that only its
	// place pairs with a text. The push left those translations out.
	UnpairedFiles []string `json:"unpaired_files,omitempty"`
	// UnreadableFiles names the translated files that could not be read.
	UnreadableFiles []string `json:"unreadable_files,omitempty"`
}

// Empty reports whether there is nothing to say.
func (p *PushedTranslations) Empty() bool {
	return p == nil || venue.CountTranslations(p.Sent) == 0 && venue.CountTranslations(p.Refused) == 0 &&
		venue.CountTranslations(p.Corrected) == 0 && venue.CountTranslations(p.Kept) == 0 &&
		len(p.UnpairedFiles) == 0 && len(p.UnreadableFiles) == 0
}

// PushResult summarizes the result of a push operation.
type PushResult struct {
	BlocksPushed int
	AssetsPushed int // number of media assets pushed (Bowrain AD-007)
	FilesScanned int
	ChunkCount   int
	WordCount    int    // total source words across pushed blocks
	PushID       string // server-assigned push correlation ID (empty if nothing stored)

	// BlocksUploaded is what actually went on the wire after diff negotiation.
	// BlocksPushed counts the locally-changed candidates; on a fresh server the
	// two must agree, and a push that reports thousands of candidates and zero
	// uploads is a keying bug this field exists to expose.
	BlocksUploaded int

	// UndeclaredCollections names recipe-owned collections the server holds
	// that this push no longer declares. Reported so the push can say so, never
	// deleted: the content grouped under them is still there.
	UndeclaredCollections []string

	// AssetsFailed counts media assets this push tried and failed to upload.
	// Asset upload is best-effort per asset, so one unreachable blob does not
	// abandon the content already stored. Each failure is still reported: an
	// image that never arrived is content the reader will not see, and
	// AssetsPushed alone cannot distinguish "nothing to send" from "everything
	// was refused".
	AssetsFailed int

	// AssetErrors names the first few asset failures, so the count above points
	// at something actionable rather than only asserting that something broke.
	AssetErrors []string

	// AssetsFirst names the kinds of media this push sent (model.MediaKind, "" for any
	// other), when it is the first of the checkout that sent any. Whoever reports the
	// push says so (WriteFirstAssets).
	AssetsFirst []string

	// AssetsTooLarge names the media over the size limit of the project, which stay
	// out, each with its file and its size.
	AssetsTooLarge []string

	// Ingest reports what the SERVER did with this push. The commit is
	// answered with 202 Accepted and a push id, and a worker applies the
	// content later. A client that stops at the 202 has reported success for
	// work that may still fail, so a push waits for the worker. One of:
	//
	//	IngestApplied   the server's ingest job completed.
	//	IngestQueued    accepted, and still being applied when the push
	//	                stopped waiting for it.
	//	IngestUnknown   the server could not be asked (no job system, older
	//	                server, status call failed).
	//	""              nothing was sent (dry run, up-to-date).
	//
	// An ingest that FAILED is never a field: it is an error from Push. A
	// checkout counts content as sent only once the venue applied it
	// (OpenPush), so the next push sends the content again.
	Ingest string

	// Governance is what the venue's review gate did not accept: approvals
	// this push carried that the pusher was not entitled to make. The content landed regardless, at translated. Nil when the push
	// carried no verdict, or when every verdict it carried was accepted.
	Governance *venue.PushGovernance

	// VerdictsRetired counts the project's own records this push brought
	// into line with the venue's answer, so the same refused verdicts are
	// not sent again on every push from here on.
	VerdictsRetired int

	// Terms and Ledger are what the push's terminology and context ledger
	// parts did, as the venue reported once its transaction committed. Nil
	// for a part the push did not carry, and for an ingest not yet confirmed.
	Terms  *venue.PushTermsOutcome
	Ledger *venue.PushLedgerOutcome
	// VoiceLeft names the voice profiles the venue already held and left as
	// they were (venue.PushParts.VoiceLeft).
	VoiceLeft []string

	// Translations says what became of the translations the project's files
	// hold and the venue lacked. Nil when there were none.
	Translations *PushedTranslations

	// Gone names the files this push declared removed from the source, as the
	// checkout saw it. Retired is what the venue did: the items it retired,
	// or Gone while the venue has not confirmed the push and on a dry run.
	// Empty after an applied push to a stream that keeps its items.
	Gone    []string
	Retired []string
	// Returned names the files the venue had retired that this push brought
	// back, with their translations.
	Returned []string
	// Kept names the files the venue holds that are missing here and that the
	// push did not declare removed: no file matched their pattern, or git
	// still tracks them.
	Kept []string
	// Outside is what the venue holds that the recipe does not mention
	// (venue.PushParts.Outside).
	Outside *venue.PushOutside

	// Merges is what the push left of the originals that somebody changed on
	// the venue (venue.PushParts.Merges). Nil when there were none, and for an
	// ingest not yet confirmed.
	Merges *venue.PushMerges
}

// Ingest states reported by PushResult.Ingest and OpenPush.State.
const (
	IngestApplied = "applied"
	IngestQueued  = "queued"
	IngestUnknown = "unknown"
	// IngestFailed names a push the venue did not apply. Push returns that as
	// an error, so no PushResult holds it.
	IngestFailed = "failed"
)

// OpenPush is a push the venue accepted that a checkout has not seen applied:
// the venue is still applying it, did not apply it, or could not be asked.
// The checkout counts what the push sent as still to be pushed.
type OpenPush struct {
	ID string `json:"id"`
	// State is IngestQueued, IngestFailed or IngestUnknown.
	State  string `json:"state"`
	SentAt string `json:"sent_at,omitempty"` // RFC 3339
	// Reason is why the venue did not apply it, for IngestFailed.
	Reason string `json:"reason,omitempty"`
}

// PullResult summarizes the result of a pull operation.
type PullResult struct {
	BlocksPulled int
	FilesWritten int
	LocalesCount int

	// DecisionsStaged is how many server-ledger decisions the pull reconciled
	// into the working store. Staged, not committed: the pull reports the
	// count so an arriving decision is never invisible, and `kapi commit`
	// remains the only door into the tracked record.
	DecisionsStaged int

	// ItemsRetired is how many items the server still streams translations
	// for whose source file this checkout no longer has: deleted or renamed
	// after it was pushed (push is additive-only, so the server never
	// forgets). Nothing can be written for them, now or on any retry, so the
	// pull skips them and moves the cursor on rather than wedging the stream.
	ItemsRetired int

	// Skipped names each item and language the pull skipped because the
	// item's source file is not in this checkout, with its collection and the
	// reason (SkipNoMatch or SkipGone). ItemsRetired counts them.
	Skipped []SkippedItem

	// DecisionsSkipped is how many arriving decisions could not be staged
	// because their variant did not parse. Reported because the stream cursor
	// is forward-only: a decision skipped on a pull is never offered again, so
	// dropping one in silence loses a review and its attribution for good.
	DecisionsSkipped int

	// CollectionsObserved is how many collections the server reported. They are
	// recorded as observation only: a pull never rewrites the governance the
	// recipe declares.
	CollectionsObserved int

	// GovernanceDiverged names recipe-owned collections the server governs
	// differently from the recipe. Reported so the divergence is visible; never
	// resolved here, because kapi.yaml is the authority.
	GovernanceDiverged []string

	// GovernanceDivergence says which part of each one differs (its point, its
	// channel, its voice) as "<collection>: <parts>". The names alone leave a
	// reader diffing two sides they cannot see.
	GovernanceDivergence []string

	// Unwritten lists the translations the pull could not write into their
	// files, in order of file, block and language. Every other translation
	// was written. The pull keeps each one its file's writer refused and tries
	// it again on every later pull of its language. A file whose every new
	// translation was refused is not written, and when it does not exist the
	// list also names each other translation it holds.
	Unwritten []UnwrittenEdition

	// Level says which translations the pull wrote: LevelLive, LevelPinned,
	// LevelBundle, LevelLastKnown or LevelSource. LevelReason says where a
	// pinned or bundled pull read from, and why a pull fell back.
	Level       string
	LevelReason string

	// Held lists the translations the pull gate held back: each one dropped a
	// code, a placeholder, a tag, link or template action its source holds, or
	// no longer parses as the message its source is. None was written, so its
	// block keeps what the file held for it (the source, in a file no earlier
	// pull wrote), and each names its rule. A held translation never fails a
	// pull, --fail-on-unwritten included: its language lags for that string.
	Held []UnwrittenEdition
	// Filled lists the translations the pull took from what earlier pulls
	// brought, because the files here lacked them: the file held the source's
	// words, or nothing.
	Filled []FilledEdition
}

// Reasons a pull skips an item, in SkippedItem.Reason.
const (
	// SkipNoMatch is an item whose recipe pattern matches no file in this
	// checkout, as for a generated file that was not generated here. The
	// server keeps such an item.
	SkipNoMatch = "pattern_matched_no_file"
	// SkipGone is an item whose source file is not in this checkout while
	// other files under its pattern are.
	SkipGone = "source_file_gone"
)

// SkippedItem is one item and language a pull skipped because the item's
// source file is not in this checkout.
type SkippedItem struct {
	// Item is the item's path, relative to the project root.
	Item string `json:"item"`
	// Language is the translation's language.
	Language string `json:"language"`
	// Collection is the recipe collection whose pattern covers the item, ""
	// for a bare entry or no pattern.
	Collection string `json:"collection,omitempty"`
	// Reason is SkipNoMatch or SkipGone.
	Reason string `json:"reason"`
}

// UnwrittenEdition is one translation a pull could not write into its file.
type UnwrittenEdition struct {
	// File is the translation's file, relative to the project root.
	File string `json:"file"`
	// Block is the key of the block the translation belongs to.
	Block string `json:"block"`
	// Language is the language of the translation.
	Language string `json:"language"`
	// Reason is why the translation was refused.
	Reason string `json:"reason"`
	// Rule names the pull gate's rule for a translation the gate held back
	// (PullResult.Held): source, stale, rejected, approved, codes,
	// placeholders, markup or message.
	Rule string `json:"rule,omitempty"`
}

// SourceConnector represents a content source that pushes to and pulls from Bowrain.
// Used by systems outside Bowrain (kapi CLI, Git hooks, CI/CD).
// Terminology: from the source system's perspective.
type SourceConnector interface {
	ConnectorBase

	// Push sends source content FROM the source system TO Bowrain.
	Push(ctx context.Context, opts PushOptions) (*PushResult, error)

	// Pull retrieves translated content FROM Bowrain TO the source system.
	Pull(ctx context.Context, opts PullOptions) (*PullResult, error)
}
