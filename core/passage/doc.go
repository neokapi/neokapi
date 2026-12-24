// Package passage defines one read every surface shares: a block shown inside
// its document, with everything recorded about it.
//
// A surface names a place with an Address: a document, a block, an edition,
// and optionally the exact words. It asks with a Request, for the block's
// container or for the whole document a page at a time, and it receives a
// Passage: the units in reading order, how richly they can be drawn, and the
// marks on them (terms, findings, voice, proposals, decisions and changes).
// A Site turns an address into the one link that opens the same place on the
// web, on a phone and on a desktop.
//
// A checkout and a server answer with the same shape, so a surface draws one
// answer wherever the content is held. The TypeScript types are generated from
// these structs (make generate-contract-types).
package passage
