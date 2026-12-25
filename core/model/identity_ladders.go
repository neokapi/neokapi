package model

// Block identifiers serve different purposes and use different fallback rules.
//
// # Storage key: convergence.BlockKey
//
// BlockKey uses Key, then Name, then ID. The document cache, overlays and state
// store need a key even when a format supplies no stable name. The final ID
// fallback permits storage but may change across reads.
//
// # History key: model.Block.ChainKey
//
// ChainKey uses Key alone and returns empty when there is none. A name or an
// address belongs to a place: another document has a block of the same one, and
// a text added above a block takes it. Either would associate unrelated
// versions. A reader of a block without a Key asks the record of its document.
//
// # Source/target pairing: convergence.BlockAddress
//
// BlockAddress returns the translation-invariant structural address, or empty.
// Formats with invariant names, such as key paths and catalog IDs, can pair
// source and target blocks through BlockKey instead.
//
// # Transfer comparison: model.BlockIdentity
//
// ContentHash describes the text; ContextHash describes the accompanying metadata.
// Together they determine whether a receiver already holds the current block.
//
// # Correlating history and state
//
// A block with a Key has the same one in history and state. One without has no
// history key, and state files it by its name. Changing BlockKey requires a
// migration of persisted state.
