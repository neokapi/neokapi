package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tools"
)

// A declared redaction policy belongs to the content. Every route that sends
// content out of kapi asks RedactionFor for the policy of the file the content
// sits in: a push, a run of one tool, a flow, the deeper look and the record
// of an edit. None of them takes a flag for it, since a flag belongs to a
// command and the policy belongs to the project.
//
// A recipe declares a policy under `defaults.redaction`, on a collection and
// on a content item (project.RedactionForPath). The most specific declaration
// governs a file and replaces the others whole.

// RedactionFor returns the redaction policy that governs the file at relPath
// in project p, or nil when none does. relPath is project-relative and
// slash-separated; "" names content that sits in no file, which
// `defaults.redaction` governs.
//
// Recipe only. `kapi extract` layers --redact / --redact-rules on top of this
// for ad-hoc runs (see resolveRedaction); every other route applies the
// declared policy and nothing else.
func RedactionFor(p *project.KapiProject, relPath string) *project.RedactionSpec {
	return p.RedactionForPath(relPath).Spec
}

// RedactionDeclared reports whether p declares a redaction policy for any of
// its files. A route that cannot name the file it guards (a flow whose tools
// serve every file of a run, the vault a route prepares before it reads)
// asks this.
func RedactionDeclared(p *project.KapiProject) bool {
	return p.DeclaresRedaction()
}

// redactionPath is the path RedactionFor reads for a file a route names: its
// path relative to the project root, or "" for no file and for a file outside
// the root, which `defaults.redaction` governs. Relative paths are read
// against the working directory.
func redactionPath(root, path string) string {
	if root == "" || path == "" {
		return ""
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	rel, _ := projectRelPath(absRoot, path)
	return rel
}

// RedactAtIngest applies a declared policy to blocks as they enter kapi, before
// anything hashes, stores or transmits them, vaulting the originals at
// vaultPath.
//
// Ingest is the only placement that makes the guarantee cheap. Redact mid-flow
// and every step before it has held the original, so safety depends on ordering
// and the ordering has to be checked (that is what ValidatePlacement does).
// Redact at ingest and the block store never holds an original, so every
// downstream destination (server, model, connector, reviewer) is safe by
// construction.
//
// It is a no-op when spec is nil, so callers can invoke it unconditionally.
func RedactAtIngest(
	ctx context.Context,
	blocks []*model.Block,
	spec *project.RedactionSpec,
	rootDir, vaultPath string,
	sourceLocale model.LocaleID,
) error {
	return RedactFileAtIngest(ctx, "", blocks, spec, rootDir, vaultPath, sourceLocale)
}

// RedactFileAtIngest is RedactAtIngest for the blocks of one file, doc being
// its project-relative path. The vault keeps each original under the file as
// well as the block, since block IDs repeat from one file to the next. An
// empty doc names content that sits in no file, whose block IDs name it
// alone.
func RedactFileAtIngest(
	ctx context.Context,
	doc string,
	blocks []*model.Block,
	spec *project.RedactionSpec,
	rootDir, vaultPath string,
	sourceLocale model.LocaleID,
) error {
	if spec == nil || len(blocks) == 0 {
		return nil
	}
	if hasDetector(spec.Detectors, "entities") {
		return errors.New("the project's redaction policy detects entities, which needs an entity-extract step that kapi does not run here, so the values the policy withholds would go out. Set the policy's detectors to [rules]")
	}
	if err := checkRedactionRules(spec); err != nil {
		return err
	}
	if vaultPath == "" {
		return errors.New("redaction is enabled but no vault path was given: kapi does not redact without a place to keep the originals")
	}
	if err := ensureVaultDir(vaultPath); err != nil {
		return err
	}
	_, err := applyRedaction(ctx, vaultDoc(doc), blocks, redactToolConfig(spec, rootDir, vaultPath, sourceLocale))
	return redaction.WithRun(err, runForProjectVault)
}

// runForProjectVault is what to run when the project vault
// (Layout.RedactionVaultPath) is a file an earlier kapi wrote. Every writer
// adds to the vault as it reads content, so a new file starts empty and fills
// on the next run. The originals of a recorded edit are in the old file alone,
// so it is moved aside, never deleted, and those edits read with their
// placeholders.
const runForProjectVault = "Move it aside and run the command again to write a new one; recorded edits keep their placeholders."

// runForBatchVault is what to run when an extraction's batch vault
// (Layout.RedactionSidecarPath) is a file an earlier kapi wrote. Its entries
// belong to the files that extraction wrote, so a new vault comes with a new
// extraction.
const runForBatchVault = "Run `kapi extract` again to write a new one with the files it extracts."

// runForPackageVault is what to run when the vault a redacted .kpz names is a
// file an earlier kapi wrote. The package and its vault are written together,
// so a new vault comes with a new package.
const runForPackageVault = "Run `kapi extract` again to write a new package and vault."

// vaultDoc is the name a vault keeps a file's originals under: its path,
// slash-separated whatever the platform.
func vaultDoc(relPath string) string { return filepath.ToSlash(relPath) }

// checkRedactionRules refuses a policy that would redact nothing: rules
// detection with no rules file finds no span, silently. Saying so keeps the
// project's owner from believing the content is protected.
func checkRedactionRules(spec *project.RedactionSpec) error {
	if spec.Rules == "" && !hasDetector(spec.Detectors, "entities") {
		return errors.New("redaction is enabled but no rules file is set. Add rules: to the redaction policy in kapi.yaml (defaults.redaction, or the redaction: of the collection or content item that contains the file)")
	}
	return nil
}

// newPolicyRedactTool builds the redact step of a declared policy. A rules file
// without rules is an error (tools.EmptyRulesError): the step would withhold
// nothing.
func newPolicyRedactTool(cfg *tools.RedactConfig) (*tools.RedactTool, error) {
	rt, err := tools.NewRedactTool(cfg)
	if err != nil {
		return nil, err
	}
	if err := rt.CheckWithholds(); err != nil {
		return nil, err
	}
	return rt, nil
}

func hasDetector(detectors []string, want string) bool {
	return slices.Contains(detectors, want)
}

func ensureVaultDir(vaultPath string) error {
	return os.MkdirAll(filepath.Dir(vaultPath), 0o700)
}
