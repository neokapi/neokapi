package host

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/kpz"
	"github.com/neokapi/neokapi/memory"
)

// A .kpz written under a redaction policy holds a token where the policy
// withholds a value. The vault stays with whoever extracted it, and kapi
// merge restores each file's own values from it. The fixture is two files
// that each withhold a different name in a block with the same ID.

// assertPackageWithholds checks that no member of the package at path, its
// manifest included, holds any of the names.
func assertPackageWithholds(t *testing.T, path string, names map[string]string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer zr.Close()
	require.NotEmpty(t, zr.File)
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		for _, name := range names {
			assert.NotContains(t, string(data), name, "%s in %s withholds the name", f.Name, filepath.Base(path))
		}
	}
}

// returnTranslation writes into the package at path a French translation of
// block tu1 of every file it carries, the token kept and "Hello" put into
// French, as a translator returns it.
func returnTranslation(t *testing.T, path string) {
	t.Helper()
	returnTranslationRuns(t, path, "tu1", redactedHello, []model.Run{model.TextR("Bonjour [REDACTED:Person]")})
}

// redactedHello is the source every fixture file carries in a redacted
// package: "Hello <name>" with the name withheld.
const redactedHello = "Hello [REDACTED:Person]"

// returnTranslationRuns writes into the package at path a French translation
// of block blockID of every file it carries, as runs, stamped with source, the
// text of the block in the package, as the translator's kapi stamps what it
// writes.
func returnTranslationRuns(t *testing.T, path, blockID, source string, runs []model.Run) {
	t.Helper()
	pkg, err := LoadWorkspace(path)
	require.NoError(t, err)
	kind := blockstore.TargetOverlayKind("fr")
	kept := pkg.Overlays[:0]
	for _, ov := range pkg.Overlays {
		if blockstore.CanonicalOverlayKind(ov.Kind) != kind {
			kept = append(kept, ov)
		}
	}
	pkg.Overlays = kept
	for _, si := range pkg.Sources {
		payload, err := json.Marshal(blockstore.TargetOverlay{Runs: runs, Status: string(model.TargetStatusDraft), Source: blockstore.SourceStamp(source)})
		require.NoError(t, err)
		pkg.Overlays = append(pkg.Overlays, kpz.OverlayDoc{
			Kind: kind, BlockHash: blockID, Payload: payload, Source: kpz.SourceDir + filepath.Base(si.SourcePath),
		})
	}
	require.NoError(t, saveWorkspace(pkg, path))
}

// mergeKpzCommand is kapi merge <package> in the project at recipe.
func mergeKpzCommand(t *testing.T, recipe string) *EnvCommand {
	t.Helper()
	cmd, _, _ := mergeCommand(t, recipe)
	cmd.Flags().Bool("no-restore", false, "")
	require.NoError(t, cmd.Flags().Set("no-memory-update", "true"))
	return cmd
}

func TestMergeRedactedKpzRestoresEachFilesName(t *testing.T) {
	a, recipe, dir := vaultProject(t)
	out := t.TempDir()
	require.NoError(t, a.RunExtractKpz(kpzExtractCommand(t, recipe, out)))
	packages := kpzPackages(t, out)
	require.Len(t, packages, len(vaultNames))

	for _, p := range packages {
		returnTranslation(t, p)
		assertPackageWithholds(t, p, vaultNames)
		require.NoError(t, a.MergeOneKpz(mergeKpzCommand(t, recipe), p))
	}
	for doc, name := range vaultNames {
		data, err := os.ReadFile(filepath.Join(dir, "src", "locales", "fr", filepath.Base(doc)))
		require.NoError(t, err, doc)
		assert.Equal(t, `{"greeting":"Bonjour `+name+`"}`, strings.TrimSpace(string(data)), doc)
	}
}

func TestMergeRedactedKpzRefusesWithoutItsVault(t *testing.T) {
	a, recipe, dir := vaultProject(t)
	out := t.TempDir()
	require.NoError(t, a.RunExtractKpz(kpzExtractCommand(t, recipe, out)))
	packages := kpzPackages(t, out)
	require.NotEmpty(t, packages)
	pkg, err := LoadWorkspace(packages[0])
	require.NoError(t, err)
	vault := project.LayoutAt(dir).RedactionSidecarPath(pkg.Redaction.VaultID)
	returnTranslation(t, packages[0])

	t.Run("absent", func(t *testing.T) {
		moved := vault + ".moved"
		require.NoError(t, os.Rename(vault, moved))
		t.Cleanup(func() { _ = os.Rename(moved, vault) })
		err := a.MergeOneKpz(mergeKpzCommand(t, recipe), packages[0])
		require.Error(t, err)
		assert.Equal(t, "merge: "+filepath.Base(packages[0])+" is redacted, and its vault is not at "+vault+
			". kapi merge wrote no file. Merge it in the project that extracted it, or extract it again", err.Error())
		assertNoFrenchFile(t, dir)
	})
	t.Run("another vault", func(t *testing.T) {
		data, err := os.ReadFile(vault)
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.WriteFile(vault, data, 0o600) })
		other, err := redaction.OpenFileVault(vault)
		require.NoError(t, err)
		other.SetID("00000000000000000000000000000000")
		require.NoError(t, other.Flush())
		err = a.MergeOneKpz(mergeKpzCommand(t, recipe), packages[0])
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is redacted with vault "+pkg.Redaction.VaultID+". The vault at "+vault+" is vault 00000000000000000000000000000000. kapi merge wrote no file")
		assertNoFrenchFile(t, dir)
	})
}

func assertNoFrenchFile(t *testing.T, dir string) {
	t.Helper()
	for doc := range vaultNames {
		assert.NoFileExists(t, filepath.Join(dir, "src", "locales", "fr", filepath.Base(doc)), "the merge writes no target file")
	}
}

// adHocNames is the name each file of the ad-hoc fixture withholds, by the
// name the package gives the file.
var adHocNames = map[string]string{
	"a.json": "Alice Archer",
	"b.json": "Bruno Black",
}

// adHocRedactedPackage writes the ad-hoc fixture and extracts it with
// kapi extract a.json b.json -o work.kpz --redact-rules redact.yaml
// --target-lang fr, the raw source carried with withSource.
func adHocRedactedPackage(t *testing.T, withSource bool) (*App, string, string) {
	t.Helper()
	t.Setenv("KAPI_KPZ_CACHE", t.TempDir())
	dir := t.TempDir()
	var srcs []string
	for base, name := range adHocNames {
		src := filepath.Join(dir, base)
		require.NoError(t, os.WriteFile(src, []byte(`{"greeting":"Hello `+name+`"}`+"\n"), 0o644))
		srcs = append(srcs, src)
	}
	rules := &redaction.RulesFile{Rules: []redaction.Rule{
		{Term: "Alice Archer", Category: redaction.CategoryPerson},
		{Term: "Bruno Black", Category: redaction.CategoryPerson},
	}}
	rulesPath := filepath.Join(dir, "redact.yaml")
	require.NoError(t, rules.Save(rulesPath))

	a := &App{SourceLang: "en", Quiet: true}
	a.InitRegistries()
	work := filepath.Join(dir, "work.kpz")
	require.NoError(t, a.ExtractRedactedToKpz(t.Context(), srcs, work, "fr", "", withSource, rulesPath))
	return a, work, dir
}

func TestExtractRedactedWorkspaceRoundTrip(t *testing.T) {
	for _, withSource := range []bool{false, true} {
		t.Run(map[bool]string{false: "skeleton", true: "with source"}[withSource], func(t *testing.T) {
			a, work, dir := adHocRedactedPackage(t, withSource)
			assertPackageWithholds(t, work, adHocNames)

			pkg, err := LoadWorkspace(work)
			require.NoError(t, err)
			require.NotNil(t, pkg.Redaction, "the manifest records that the package is redacted")
			if withSource {
				require.Len(t, pkg.Source, len(adHocNames))
				for _, s := range pkg.Source {
					data, err := kpz.ReadAll(s.Content)
					require.NoError(t, err)
					assert.Equal(t, `{"greeting":"Hello [REDACTED:Person]"}`, strings.TrimSpace(string(data)), s.Path)
				}
			}
			v, err := redaction.OpenFileVault(work + ".vault")
			require.NoError(t, err, "the vault sits beside the package")
			assert.Equal(t, pkg.Redaction.VaultID, v.ID())
			for doc, name := range adHocNames {
				got, ok := v.Get(doc, "tu1", "rdx1")
				require.True(t, ok, doc)
				assert.Equal(t, name, got.Original, doc)
			}

			returnTranslation(t, work)
			assertPackageWithholds(t, work, adHocNames)
			merged := filepath.Join(dir, "translated")
			require.NoError(t, a.MergeFromKpz(t.Context(), work, merged))
			for base, name := range adHocNames {
				data, err := os.ReadFile(filepath.Join(merged, base))
				require.NoError(t, err, base)
				assert.Equal(t, `{"greeting":"Bonjour `+name+`"}`, strings.TrimSpace(string(data)), base)
			}
		})
	}
}

// A pack keeps the record: the package a transform packs back is still
// marked as redacted, so its merge still needs the vault.
func TestPackKeepsTheRedactionRecord(t *testing.T) {
	a, work, _ := adHocRedactedPackage(t, true)
	before, err := LoadWorkspace(work)
	require.NoError(t, err)
	returnTranslation(t, work)
	require.NoError(t, runToolOnKpz(a, work, "case-transform", map[string]any{"mode": "upper"}))
	require.NoError(t, a.PackKpz(t.Context(), work))
	after, err := LoadWorkspace(work)
	require.NoError(t, err)
	require.NotNil(t, after.Redaction)
	assert.Equal(t, before.Redaction.VaultID, after.Redaction.VaultID)
}

// The content-memory prefill of a redacted .kpz is looked up from the source
// as the policy leaves it, and it is stamped with that source, the one the
// package carries. A merge of the package as it came back writes the prefill
// with each file's name restored, so the stamp never reads as stale.
func TestRedactedKpzPrefillIsStampedWithThePackageSource(t *testing.T) {
	a, recipe, dir := vaultProject(t)
	layout, err := project.LayoutFor(recipe)
	require.NoError(t, err)
	db, err := a.ProjectDB(context.Background(), layout.Root)
	require.NoError(t, err)
	require.NoError(t, db.Memory().Add(context.Background(), memory.Entry{
		ID: "m1", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR("Hello [REDACTED:Person]")},
			"fr": {model.TextR("Bonjour [REDACTED:Person]")},
		},
	}))
	out := t.TempDir()
	cmd := kpzExtractCommand(t, recipe, out)
	require.NoError(t, cmd.Flags().Set("no-memory", "false"))
	require.NoError(t, a.RunExtractKpz(cmd))
	packages := kpzPackages(t, out)
	require.Len(t, packages, len(vaultNames))

	for _, p := range packages {
		assertPackageWithholds(t, p, vaultNames)
		pkg, err := LoadWorkspace(p)
		require.NoError(t, err)
		var prefills []blockstore.TargetOverlay
		for _, ov := range pkg.Overlays {
			if blockstore.CanonicalOverlayKind(ov.Kind) != blockstore.TargetOverlayKind("fr") {
				continue
			}
			var o blockstore.TargetOverlay
			require.NoError(t, json.Unmarshal(ov.Payload, &o))
			prefills = append(prefills, o)
		}
		require.Len(t, prefills, 1, filepath.Base(p))
		assert.Equal(t, blockstore.SourceStamp("Hello [REDACTED:Person]"), prefills[0].Source, "the stamp names the source the package carries")
		require.NoError(t, a.MergeOneKpz(mergeKpzCommand(t, recipe), p))
	}
	for doc, name := range vaultNames {
		data, err := os.ReadFile(filepath.Join(dir, "src", "locales", "fr", filepath.Base(doc)))
		require.NoError(t, err, doc)
		assert.Equal(t, `{"greeting":"Bonjour `+name+`"}`, strings.TrimSpace(string(data)), doc)
	}
}
