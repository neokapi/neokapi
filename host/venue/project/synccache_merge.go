package project

import (
	"bytes"
	"encoding/json"
	"maps"

	"github.com/neokapi/neokapi/host/venue/config"
)

// The sync cache file belongs to every process on the checkout, and each
// writer saves the whole of it. A writer that saved what it loaded would put
// back a value another one has replaced since. So a writer keeps a copy of the
// cache as it read it (Clone) and saves a merge under the sync lock
// (MergeSyncCache). A writer that sets one field loads, changes and saves
// under the same lock (UpdateSyncCache).

// Clone returns a copy of the cache that shares nothing with it.
func (c *SyncCache) Clone() *SyncCache {
	if c == nil {
		return nil
	}
	data, err := json.Marshal(c)
	if err != nil {
		return newEmptySyncCache()
	}
	out := newEmptySyncCache()
	if err := json.Unmarshal(data, out); err != nil {
		return newEmptySyncCache()
	}
	if out.Files == nil {
		out.Files = map[string]*FileCache{}
	}
	return out
}

// MergeSyncCache returns the cache a writer saves over the file. read is the
// cache as this writer read it, held is what it holds now, and file is what
// the file holds now. The caller holds the sync lock.
//
// A field this writer did not change is saved as the file holds it. A field it
// changed is saved as it holds it, so of two writers that changed one field
// the one that saves later wins: the locked saves are ordered, and each writer
// took its value from its own contact with the venue. A map is merged by key
// the same way, so two writers that pushed different files keep both files'
// hashes. The time of the last sync only reports, and the later of the two is
// saved.
func MergeSyncCache(read, held, file *SyncCache) *SyncCache {
	if held == nil {
		return orEmpty(file).Clone()
	}
	read, held, file = orEmpty(read).Clone(), held.Clone(), orEmpty(file).Clone()
	// The file and the writer can describe different destinations (the server
	// and project the file belongs to). A writer that moved the cache to
	// another destination since it read it saves its cache whole, because
	// nothing the file holds is true of the new one. When another writer did,
	// the file stays as it is: this writer's cache describes a destination the
	// checkout has left.
	if hasDestination(file) && !sameDestination(held, file) {
		if sameDestination(held, read) {
			return file
		}
		return held
	}
	out := file
	takeChanged(&out.ServerURL, read.ServerURL, held.ServerURL)
	takeChanged(&out.Workspace, read.Workspace, held.Workspace)
	takeChanged(&out.ProjectID, read.ProjectID, held.ProjectID)
	takeChanged(&out.ActiveStream, read.ActiveStream, held.ActiveStream)
	takeChanged(&out.DecisionsSynced, read.DecisionsSynced, held.DecisionsSynced)
	takeChanged(&out.GovernanceAgreed, read.GovernanceAgreed, held.GovernanceAgreed)
	takeChanged(&out.GovernanceHead, read.GovernanceHead, held.GovernanceHead)
	out.AssetsTold = out.AssetsTold || held.AssetsTold
	takeChanged(&out.OpenPush, read.OpenPush, held.OpenPush)
	takeChanged(&out.ClaimToken, read.ClaimToken, held.ClaimToken)
	takeChanged(&out.ServerMeta, read.ServerMeta, held.ServerMeta)
	takeChanged(&out.ConceptBaseline, read.ConceptBaseline, held.ConceptBaseline)
	takeChanged(&out.TermsProposal, read.TermsProposal, held.TermsProposal)
	if held.LastSync.After(out.LastSync) {
		out.LastSync = held.LastSync
	}
	out.Files = mergeByKey(read.Files, held.Files, out.Files)
	out.WritesSent = mergeByKey(read.WritesSent, held.WritesSent, out.WritesSent)
	out.TranslationsRead = mergeByKey(read.TranslationsRead, held.TranslationsRead, out.TranslationsRead)
	out.Unwritten = mergeByKey(read.Unwritten, held.Unwritten, out.Unwritten)
	out.Pulled = mergeByKey(read.Pulled, held.Pulled, out.Pulled)
	out.ServerContext = mergeByKey(read.ServerContext, held.ServerContext, out.ServerContext)
	if out.Files == nil {
		out.Files = map[string]*FileCache{}
	}
	return out
}

// takeChanged sets *out to held when held differs from read.
func takeChanged[T any](out *T, read, held T) {
	if !sameValue(read, held) {
		*out = held
	}
}

// mergeByKey returns file with each key this writer changed since it read the
// map (added, replaced or removed) as this writer holds it.
func mergeByKey[V any](read, held, file map[string]V) map[string]V {
	out := maps.Clone(file)
	keys := make(map[string]struct{}, len(read)+len(held))
	for k := range read {
		keys[k] = struct{}{}
	}
	for k := range held {
		keys[k] = struct{}{}
	}
	for k := range keys {
		r, inRead := read[k]
		h, inHeld := held[k]
		if inRead == inHeld && sameValue(r, h) {
			continue
		}
		if !inHeld {
			delete(out, k)
			continue
		}
		if out == nil {
			out = map[string]V{}
		}
		out[k] = h
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// sameValue reports whether a and b are saved as the same bytes.
func sameValue[T any](a, b T) bool {
	da, errA := json.Marshal(a)
	db, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(da, db)
}

// hasDestination reports whether c names a server and a project.
func hasDestination(c *SyncCache) bool { return c.ServerURL != "" && c.ProjectID != "" }

// sameDestination reports whether a and b can describe one server and
// project: each field is the same, or one of them leaves it unset.
func sameDestination(a, b *SyncCache) bool {
	sameServer := a.ServerURL == "" || b.ServerURL == "" ||
		config.NormalizeServerURL(a.ServerURL) == config.NormalizeServerURL(b.ServerURL)
	sameProject := a.ProjectID == "" || b.ProjectID == "" || a.ProjectID == b.ProjectID
	return sameServer && sameProject
}

func orEmpty(c *SyncCache) *SyncCache {
	if c == nil {
		return newEmptySyncCache()
	}
	return c
}
