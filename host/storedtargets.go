package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
)

// A producer (the AI and MT translate tools) keeps what it drafted as a
// `targets/<locale>` overlay in the project block store, a cache under `work/`
// in the checkout's state directory. It serves a block from it rather than
// calling a provider while the source and its configuration stand
// (tool.StoredTargetReuser).
// `kapi up --plan` asks the same question of the same store, through the
// helpers here. The drafts themselves live in their homes: a delivered file,
// or the workspace home for a locale whose files are withheld (workhome.go).

// storedTargetKey names the overlay the store holds for one block of a unit:
// the `targets/<locale>` kind and the key the producers wrote it under. That
// key is blockstore.OverlayKey as the file runner tags it (the source's
// project namespace, the block's id). ok is false for a block no producer keys a
// stored target by, so a reader skips exactly what a writer never wrote.
func storedTargetKey(u VerifyUnit, b *model.Block) (kind, key string, ok bool) {
	if b == nil || !b.Translatable || b.ID == "" {
		return "", "", false
	}
	rel := blockstore.SourceNamespace(u.ProjectRoot, u.SourcePath)
	return blockstore.TargetOverlayKind(model.LocaleID(u.Locale)), blockstore.StoreKey(rel, b.ID, b.SourceText()), true
}

// storedTargetStore resolves the block store to read stored targets from, or
// nil when this build or this project has none.
//
// The store file has to be there already. Opening one creates it, and this is a
// read on a path every measurement takes, `up --plan` and a cold checkout
// among them: a dry run that leaves a database behind has written to the
// project it promised to only price.
func (a *App) storedTargetStore(ctx context.Context, root string) blockstore.Store {
	store, _ := a.openStoredTargets(ctx, root)
	return store
}

// openStoredTargets is storedTargetStore with the error of a store that is
// there and cannot be opened.
func (a *App) openStoredTargets(ctx context.Context, root string) (blockstore.Store, error) {
	layout, err := project.ResolveLayout(root)
	if err != nil {
		return nil, err
	}
	if held, err := storage.Exists(layout.StorePath()); err != nil || !held {
		return nil, err
	}
	db, err := a.ProjectDB(ctx, root)
	if err != nil || db == nil {
		return nil, err
	}
	// Autocommit: this is a read, and a read-only session on the transactional
	// handle would hold the write permit for its whole life, parking any
	// converge run writing beside it.
	return db.BlocksAutocommit(), nil
}

// newerDraft reports whether a run made a translation of b into locale for the
// source as it reads, and b has another one. That is so for a language that a
// ship gate withholds: its new drafts are in the project's store until the
// gate passes or `kapi merge` writes them. rel is the document's path in the
// project. An error means that the store could not be read.
func (a *App) newerDraft(ctx context.Context, root, rel string, b *model.Block, locale model.LocaleID) (bool, error) {
	kind, key, ok := storedTargetKey(VerifyUnit{ProjectRoot: root, SourcePath: filepath.Join(root, filepath.FromSlash(rel)), Locale: string(locale)}, b)
	if !ok {
		return false, nil
	}
	store, err := a.openStoredTargets(ctx, root)
	if err != nil {
		return false, fmt.Errorf("open the stored targets: %w", err)
	}
	if store == nil {
		return false, nil
	}
	sess, err := store.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("read the stored targets: %w", err)
	}
	defer sess.Close()
	o, err := sess.GetOverlay(kind, key)
	if errors.Is(err, blockstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s overlay for block %s: %w", kind, key, err)
	}
	var stored blockstore.TargetOverlay
	if err := json.Unmarshal(o.Payload, &stored); err != nil {
		return false, fmt.Errorf("read %s overlay for block %s: %w", kind, key, err)
	}
	draft, current := stored.For(b, locale)
	text := draft.TargetText()
	return current && strings.TrimSpace(text) != "" && text != b.TargetText(locale), nil
}

// unstampedDrafts counts, per target locale, the blocks of the project's
// current extraction whose stored draft carries no source stamp
// (blockstore.TargetOverlay.Unstamped). An earlier kapi wrote those drafts. A
// merge writes none of them, whatever the target file holds, so they are work
// for the loop: a translating pass drafts each block again and stamps the
// draft. A project with no store has none.
func (a *App) unstampedDrafts(ctx context.Context, root string, locales []model.LocaleID) (map[string]int, error) {
	store := a.storedTargetStore(ctx, root)
	if store == nil || len(locales) == 0 {
		return nil, nil
	}
	sess, err := store.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the stored targets: %w", err)
	}
	defer sess.Close()
	translatable := true
	var keys []string
	for b, err := range sess.Blocks(blockstore.BlockFilter{Translatable: &translatable}) {
		if err != nil {
			return nil, fmt.Errorf("read the stored blocks: %w", err)
		}
		// The block's Hash is the key its overlays are written under
		// (blockstore.StoreKey).
		key := b.Hash
		if key == "" {
			key = b.ID
		}
		keys = append(keys, key)
	}
	var out map[string]int
	for _, loc := range locales {
		kind := blockstore.TargetOverlayKind(loc)
		for _, key := range keys {
			o, err := sess.GetOverlay(kind, key)
			if errors.Is(err, blockstore.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read %s overlay for block %s: %w", kind, key, err)
			}
			var p blockstore.TargetOverlay
			if len(o.Payload) == 0 || json.Unmarshal(o.Payload, &p) != nil || !p.Unstamped() {
				continue
			}
			if out == nil {
				out = map[string]int{}
			}
			out[string(loc)]++
		}
	}
	return out, nil
}
