package host

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// OpenTermsSQLite opens the terms store a `kapi terms` subcommand operates on,
// and returns it with a label naming where it came from and a release function
// the caller must defer. See OpenMemorySQLite for why the release function
// exists.
func (a *App) OpenTermsSQLite(cmd Command) (terms.Terminology, string, func(), error) {
	noop := func() {}
	sel, err := a.ResolveTermsCmdStore(cmd)
	if err != nil {
		return nil, "", noop, err
	}
	if sel.InProject() {
		w, err := a.Projector(CmdContext(cmd), sel.Root)
		if err != nil {
			return nil, "", noop, err
		}
		tb := termsWriter(w)
		if tb == nil {
			return nil, projectLayoutAt(sel.Root).StorePath(), noop, fmt.Errorf("open terms: %w", projectdb.ErrNoStore)
		}
		return tb, a.contextStorePath(CmdContext(cmd), sel.Root), noop, nil
	}
	tb, err := terms.NewSQLiteStore(sel.Path)
	if err != nil {
		return nil, sel.Path, noop, fmt.Errorf("open terms: %w", err)
	}
	return tb, sel.Path, func() { _ = tb.Close() }, nil
}

// OpenTermsForWrite is OpenTermsSQLite for a command that writes terms. run is
// that command, which the error gives as the one for a person to run.
//
// The terms of a project apply for everyone working in it, so only a person
// writes them (contextop.PersonDecides). An agent gets an error before the store
// opens: its write would stand as a suggestion that no list shows. A store set
// with --file, --name or --local is a file of its own, and anyone writes it.
func (a *App) OpenTermsForWrite(cmd Command, run string) (terms.Terminology, string, func(), error) {
	noop := func() {}
	sel, err := a.ResolveTermsCmdStore(cmd)
	if err != nil {
		return nil, "", noop, err
	}
	if sel.InProject() {
		resolved, err := a.commandActor()
		if err != nil {
			return nil, "", noop, err
		}
		if err := contextop.PersonDecides(contextop.Transition{
			Actor: resolved.Actor, Kind: contextop.KindImport, Subject: optypes.SubjectTerm,
		}); err != nil {
			return nil, "", noop, fmt.Errorf("%s may not write terms into this project. They apply for everyone working in it, so a person decides on them. "+
				"To propose a term, run `kapi context note --term <used> --instead-of <avoided> --seen-in <file>`. "+
				"To write these terms, ask the person working here to run `%s`: %w", resolved.Actor.String(), run, contextop.ErrRefused)
		}
	}
	return a.OpenTermsSQLite(cmd)
}

// ResolveTermsCmdStore picks the terms store a `kapi terms` subcommand operates
// on. An explicit --name/--file/--local flag always wins and selects a
// standalone store; otherwise the project resolution applies (ResolveTermsStore)
// so `kapi terms lookup`/`import` see the same vocabulary `kapi check --ship`
// and `kapi term-check` enforce. Outside a project it falls back to ./terms.db.
func (a *App) ResolveTermsCmdStore(cmd Command) (StoreSelection, error) {
	name, local, file := resourceFlags(cmd)
	if name == "" && file == "" && !local {
		sel, err := a.ResolveTermsStore(cmd, project.GovernancePoint{})
		if err != nil {
			return StoreSelection{}, err
		}
		if sel.Bound() {
			return sel, nil
		}
	}
	path, err := resolveResourcePath(cmd, "terms", folderTermsFile)
	if err != nil {
		return StoreSelection{}, err
	}
	return StoreSelection{Path: path}, nil
}

// TermsFileFormats names the terms file formats, in the order they are offered
// to a user who has to pick one.
var TermsFileFormats = []string{"bundle", "csv", "tsv", "json", "tbx"}

// ResolveTermsImportFormat maps the --format flag (or, for "auto", the file
// extension) to the format `kapi terms import` should read path as.
//
// "auto" identifies the file; it never guesses. Falling back to CSV would not
// even fail loudly: the CSV reader skips every row it cannot turn into a
// concept, so a zip archive imports as "0 concepts" and exits 0 — success-shaped
// output for a file that was never read.
func ResolveTermsImportFormat(flag, path string) (string, error) {
	if name := strings.ToLower(flag); name != "" && name != "auto" {
		return name, nil
	}
	if ktb.IsBundlePath(path) {
		return "bundle", nil
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv":
		return "csv", nil
	case ".tsv":
		return "tsv", nil
	case ".json":
		return "json", nil
	case ".tbx":
		return "tbx", nil
	}
	return "", fmt.Errorf(
		"cannot identify %s: %q is not a terms extension (expected %s, .csv, .tsv, .json or .tbx); pass --format (%s) to set the format",
		filepath.Base(path), format.Ext(path), ktb.Ext, strings.Join(TermsFileFormats, ", "))
}

// ResolveTermsExportFormat maps the --format flag (or, for "auto", the -o
// extension) to the format `kapi terms export` should write.
//
// Unlike import, "auto" may fall back to a default: an output path says what
// the caller wants written, not what an unread file already is, and stdout
// carries no extension at all. A native bundle path wins over the default even
// when the flag is set, so `kapi terms export -o seeds/terms.json` writes the
// lossless bundle rather than the lossy JSON interchange doc.
func ResolveTermsExportFormat(flag, path string, explicit bool) string {
	if explicit {
		return strings.ToLower(flag)
	}
	if ktb.IsBundlePath(path) {
		return "bundle"
	}
	return strings.ToLower(flag)
}

// ImportKTBFile writes a native .terms.json bundle into a store that has nothing else in
// it, as the labs do. A concept of the bundle replaces a stored one with the same id.
// AddKTBFile joins them.
func ImportKTBFile(ctx context.Context, tb terms.Terminology, r io.Reader) (int, error) {
	file, err := ktb.Decode(r)
	if err != nil {
		return 0, fmt.Errorf("parse ktb: %w", err)
	}
	return addConcepts(ctx, tb, file)
}

// AddKTBFile adds the terms of a native .terms.json bundle to those of a store, as the
// import of any other terms file does (terms.ImportResult), and then the bundle's
// relations.
func AddKTBFile(ctx context.Context, tb terms.Terminology, r io.Reader) (terms.ImportResult, error) {
	file, err := ktb.Decode(r)
	if err != nil {
		return terms.ImportResult{}, fmt.Errorf("parse ktb: %w", err)
	}
	return joinBundle(ctx, tb, file, terms.ImportConcepts)
}

// addProjectTerms adds the terms of a project's own terms file to those of its store
// (terms.ImportProjectConcepts), and then the file's relations. The concepts hold in
// profile, or in the whole project when it is empty. The scope is set before they are
// joined, because concepts of different profiles are never one.
func addProjectTerms(ctx context.Context, tb terms.Terminology, r io.Reader, profile string) (terms.ImportResult, error) {
	file, err := ktb.Decode(r)
	if err != nil {
		return terms.ImportResult{}, fmt.Errorf("parse ktb: %w", err)
	}
	for i := range file.Concepts {
		file.Concepts[i].ScopeToProfile(profile)
	}
	return joinBundle(ctx, tb, file, terms.ImportProjectConcepts)
}

// joinBundle writes the concepts of a bundle with join, and then its relations between the
// ids that the concepts are stored under.
func joinBundle(ctx context.Context, tb terms.Terminology, file *ktb.File,
	join func(context.Context, terms.Terminology, []termtypes.Concept) (terms.ImportResult, error),
) (terms.ImportResult, error) {
	result, err := join(ctx, tb, file.Concepts)
	if err != nil {
		return result, err
	}
	for _, rel := range file.Relations {
		rel.SourceID, rel.TargetID = cmp.Or(result.StoredAs[rel.SourceID], rel.SourceID), cmp.Or(result.StoredAs[rel.TargetID], rel.TargetID)
		if err := tb.AddRelation(ctx, rel); err != nil {
			return result, fmt.Errorf("add relation %s: %w", rel.ID, err)
		}
	}
	return result, nil
}

// addConcepts writes a decoded bundle into tb: every concept, then every
// relation. Relations come second because the store rejects an edge whose
// endpoints are not both present, and they are written at all because the
// bundle is the terms store's lossless form — a compile that dropped the edges
// would make a wipe-and-reseed lose the graph the file carries.
func addConcepts(ctx context.Context, tb terms.Terminology, file *ktb.File) (int, error) {
	for _, c := range file.Concepts {
		if err := tb.AddConcept(ctx, c); err != nil {
			return 0, fmt.Errorf("add concept %s: %w", c.ID, err)
		}
	}
	for _, rel := range file.Relations {
		if err := tb.AddRelation(ctx, rel); err != nil {
			return 0, fmt.Errorf("add relation %s: %w", rel.ID, err)
		}
	}
	return len(file.Concepts), nil
}

// ExportKTB writes the whole terms as a deterministic, lossless .terms.json
// bundle — the native form for committing a terms store to git.
func ExportKTB(ctx context.Context, tb terms.Terminology, w io.Writer) error {
	return exportTerms(ctx, tb, w, ktb.Marshal)
}

func exportTerms(ctx context.Context, tb terms.Terminology, w io.Writer, marshal func(*ktb.File) ([]byte, error)) error {
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return fmt.Errorf("list concepts: %w", err)
	}
	file := ktb.FromConcepts(concepts)
	// The relations ride along so the bundle is what its documentation claims:
	// lossless. A bundle that carried only concepts could not reproduce the
	// store it came from, which is the one thing the native form is for.
	relations, err := tb.ListRelations(ctx, nil)
	if err != nil {
		return fmt.Errorf("list relations: %w", err)
	}
	file.Relations = relations
	data, err := marshal(file)
	if err != nil {
		return fmt.Errorf("marshal terms bundle: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("write terms bundle: %w", err)
	}
	return nil
}
