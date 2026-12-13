package project

import "encoding/json"

// HeldEdition is one translation a pull received and could not write into its
// file. The server's change feed is forward-only and the project's position
// moves past it, so the sync cache is the only place it is kept
// (SyncCache.Unwritten). Each later pull of its language tries it again.
type HeldEdition struct {
	// File is the translation's file, relative to the project root.
	File string `json:"file"`
	// Language is the language of the translation.
	Language string `json:"language"`
	// Key is the key of the block as the refusal named it.
	Key string `json:"key"`
	// Reason is why the last pull that tried it was refused.
	Reason string `json:"reason"`
	// Rule names the pull gate's rule when the gate held it back, rather than
	// the change service or the writer refusing it.
	Rule string `json:"rule,omitempty"`
	// Block is the block as the server sent it, holding this one translation.
	Block json.RawMessage `json:"block"`
}

// SetUnwritten records held as every translation held for stream.
func (c *SyncCache) SetUnwritten(stream string, held []HeldEdition) {
	if len(held) == 0 {
		delete(c.Unwritten, stream)
		return
	}
	if c.Unwritten == nil {
		c.Unwritten = map[string][]HeldEdition{}
	}
	c.Unwritten[stream] = held
}
