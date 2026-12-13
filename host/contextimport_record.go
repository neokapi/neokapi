package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/workspace"
)

// What an import leaves on the record, and what it skips on the next run.
//
// An import writes a line per file into the project's context history, with
// the file's name and the digest of the bytes read.
//
// The digests are also what a second run skips on. A file is read only when
// its bytes differ from what this checkout last read and from what the
// project's store last took in from that path. A profile or concept edited in
// the store keeps the edit until a checkout's file changes.

// importScribe writes an import's operations into the project's context log.
//
// ops is nil for a recipe carrying neither an id nor a name. Such a project has
// no context log to write to, so the import reads its files and says on the
// result that nothing was recorded.
type importScribe struct {
	ops   *contextOpsSession
	actor optypes.Actor
	note  string
}

// importScribe opens the log an import records into, and settles who is
// recording before anything is read.
//
// A person runs an import. The context policy says so for the import operation
// each file is recorded as, and asking here means an import an agent started leaves the
// store as it found it rather than stopping part way through.
func (a *App) importScribe(ctx context.Context, recipePath string) (*importScribe, error) {
	resolved, err := a.commandActor()
	if err != nil {
		return nil, err
	}
	if resolved.Actor.Kind != optypes.ActorPerson {
		return nil, fmt.Errorf("%s may not import context: reading a checkout's context files puts them in force for everyone working in this project, which a person decides: ask the person working here to run `kapi store import`: %w",
			resolved.Actor.String(), contextop.ErrRefused)
	}
	scribe := &importScribe{actor: resolved.Actor}
	if identity, _ := recipeIdentity(recipePath); identity == "" {
		return scribe, nil
	}
	ops, err := a.contextOps(ctx, recipePath)
	if err != nil {
		return nil, err
	}
	scribe.ops = ops
	return scribe, nil
}

// records reports whether the import has a log to write to.
func (s *importScribe) records() bool { return s != nil && s.ops != nil }

// read records one context file the import put into the store, naming what the
// file holds and the bytes it held.
//
// The marker carries who wrote the file as its git history records it, when
// it does (importAuthorship). root is the layout's root the file sits under.
//
// id is the operation id drawID gave the read, which the store writes name
// as their cause.
func (s *importScribe) read(ctx context.Context, root string, src contextSource, n int, digest, id string) error {
	if !s.records() {
		return nil
	}
	marker := importSourceOf(src, n)
	importAuthorship(ctx, root, src, marker)
	return s.recordAs(ctx, id, src.rel, digest, importSubjectText(src, n), marker)
}

// attribute records who wrote an unchanged file, from its git history, when
// no import record in the log says so yet: a file read before imports
// carried their authorship. The record reads nothing into the store
// (contextop.ImportSource.Attributes). attributed holds the files a record
// already speaks for, and gains the one this records.
func (s *importScribe) attribute(ctx context.Context, root string, src contextSource, digest string, attributed map[string]bool) error {
	if !s.records() || attributed[src.rel] || (src.kind != sourceKindTerms && src.kind != sourceKindVoice) {
		return nil
	}
	marker := importSourceOf(src, 0)
	marker.Count, marker.Attributes = 0, true
	importAuthorship(ctx, root, src, marker)
	if marker.WrittenBy == nil && len(marker.Rows) == 0 {
		return nil
	}
	attributed[src.rel] = true
	return s.record(ctx, src.rel, digest, "who wrote "+src.rel+", from its git history", marker)
}

// attributed lists the files of the project an import record in the log
// already says who wrote.
func (s *importScribe) attributed(ctx context.Context, project workspace.ProjectKey) (map[string]bool, error) {
	out := map[string]bool{}
	if !s.records() {
		return out, nil
	}
	records, err := s.ops.ledger.Records(ctx, contextop.Filter{Project: project, Kinds: []contextop.Kind{contextop.KindImport}})
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if in, ok := r.ImportOf(); ok && (in.WrittenBy != nil || len(in.Rows) > 0) {
			out[in.Path] = true
		}
	}
	return out, nil
}

// drawID draws the id the next import operation is recorded under, or ""
// when the import has no log to record into.
func (s *importScribe) drawID() string {
	if !s.records() {
		return ""
	}
	return workspace.NewOpID(time.Now(), "")
}

// readRecord records the decision record the import read. A record is a
// directory of shards rather than one file, so it is recorded as the directory
// with the number of decisions it carried, and its digest is the one
// state.CommittedDigest takes over every shard.
func (s *importScribe) readRecord(ctx context.Context, rel string, n int, digest string) error {
	return s.record(ctx, rel, digest, fmt.Sprintf("decision record %s, %s", rel, pluralUnit(n, "decision", "decisions")),
		&contextop.ImportSource{Source: contextop.ImportDecisions, Path: rel, Count: n})
}

// record appends one import operation naming a source the import read. What a
// person imports is established from the start.
//
// The evidence carries the source's project-relative path and the SHA-256 of
// the bytes that were read (over every shard, for the decision record), so a
// reader of the log can tell which version of a source is in force.
func (s *importScribe) record(ctx context.Context, rel, digest, subject string, source *contextop.ImportSource) error {
	return s.recordAs(ctx, "", rel, digest, subject, source)
}

// recordAs is record under id, or under an id the log draws when id is "".
func (s *importScribe) recordAs(ctx context.Context, id, rel, digest, subject string, source *contextop.ImportSource) error {
	if !s.records() {
		return nil
	}
	evidence := []optypes.Evidence{{Path: rel}}
	if digest != "" {
		evidence[0].Quote = "sha256:" + digest
	}
	r := s.ops.stamp(contextop.Record{
		Actor:    s.actor,
		Kind:     contextop.KindImport,
		Subject:  optypes.Subject{Kind: optypes.SubjectNote, Text: subject},
		Evidence: evidence,
		Note:     s.note,
		Import:   source,
	}, evidence)
	var err error
	if id != "" {
		_, err = s.ops.ledger.AppendAs(ctx, id, r)
	} else {
		_, err = s.ops.ledger.Append(ctx, r)
	}
	if err != nil {
		return teachRefusal(err)
	}
	return nil
}

// importSubjectText says what one source carried, in the words the log prints.
func importSubjectText(src contextSource, n int) string {
	switch src.kind {
	case sourceKindTerms:
		return fmt.Sprintf("terms bundle %s, %s", src.rel, pluralUnit(n, "concept", "concepts"))
	case sourceKindMemory:
		return fmt.Sprintf("content-memory bundle %s, %s", src.rel, pluralUnit(n, "entry", "entries"))
	case sourceKindVoice:
		return "voice profile " + src.rel
	}
	return src.rel
}

// importSourceOf is the marker an import operation carries for one source,
// so a reader tells what it read without parsing the subject text.
func importSourceOf(src contextSource, n int) *contextop.ImportSource {
	out := &contextop.ImportSource{Path: src.rel, Count: n}
	switch src.kind {
	case sourceKindTerms:
		out.Source = contextop.ImportTerms
	case sourceKindMemory:
		out.Source = contextop.ImportMemory
	case sourceKindVoice:
		out.Source = contextop.ImportVoice
		out.Count = 1
	}
	return out
}

// importStamps maps a context file to the digest it held when a checkout read
// it.
type importStamps map[importStampID]string

// importStampID addresses one stamp: the project whose store the file was read
// into, the checkout that read it, and the file inside that checkout.
type importStampID struct {
	project  workspace.ProjectKey
	checkout string
	path     string
}

// importStampKey addresses the stamp for one file in one checkout.
func importStampKey(project workspace.ProjectKey, checkout, rel string) importStampID {
	return importStampID{project: project, checkout: checkout, path: rel}
}

// normalizedCheckout spells a checkout root the way every stamp keyed by it is
// spelled, so a tree reached through a symlink stamps the same rows as the tree
// itself.
func normalizedCheckout(root string) string { return NormalizeCheckoutPath(root) }

// loadImportStamps reads what this checkout has already read into this
// project's store.
func (a *App) loadImportStamps(ctx context.Context, project workspace.ProjectKey, checkout string) (importStamps, error) {
	stamps := importStamps{}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return stamps, nil
	}
	held, err := ws.ContextImports(ctx, project, checkout)
	if err != nil {
		return nil, err
	}
	for _, s := range held {
		stamps[importStampKey(s.Project, s.Checkout, s.Path)] = s.Digest
	}
	return stamps, nil
}

// lastProjectImports reads, for each file any checkout has read into this
// project's store, the digest of the most recent read.
//
// The answer is empty unless the store at root is kept under project. A recipe
// with neither an id nor a name, or one in a file not named kapi.yaml, keys
// its store by the checkout (projectStores.bindWorkspace). No other checkout
// reads into that store, so a stamp another checkout left under the recipe's
// name says nothing about what it holds.
func (a *App) lastProjectImports(ctx context.Context, root string, project workspace.ProjectKey) (map[string]string, error) {
	last := map[string]string{}
	if project == "" {
		return last, nil
	}
	if key, ok := a.projectStoreKey(root); !ok || key != project {
		return last, nil
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return last, nil
	}
	held, err := ws.LastContextImports(ctx, project)
	if err != nil {
		return nil, err
	}
	for _, s := range held {
		last[s.Path] = s.Digest
	}
	return last, nil
}

// saveImportStamps writes the stamps back, so the next run of the same import
// reads only what has moved.
func (a *App) saveImportStamps(ctx context.Context, stamps importStamps) error {
	if len(stamps) == 0 {
		return nil
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return err
	}
	if ws == nil {
		return nil
	}
	rows := make([]workspace.ContextImportStamp, 0, len(stamps))
	for id, digest := range stamps {
		rows = append(rows, workspace.ContextImportStamp{
			Project:  id.project,
			Checkout: id.checkout,
			Path:     id.path,
			Digest:   digest,
		})
	}
	return ws.NoteContextImports(ctx, rows...)
}

// fileDigest is the SHA-256 of a file's bytes, as lower-case hex. The file is
// opened through root and must be a regular file beneath it.
func fileDigest(root, path string) (string, error) {
	f, err := rootpath.OpenRegular(root, path)
	if err != nil {
		return "", fmt.Errorf("read context source: %w", err)
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", fmt.Errorf("read context source %s: %w", path, err)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
