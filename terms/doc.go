// Package terms provides terminology management following TBX principles.
// A [Terminology] stores language-neutral concepts (termtypes.Concept), each
// with terms (termtypes.Term) across multiple locales. It supports lookup by source
// text, domain filtering, and voice vocabulary tracking. Implementations
// include [InMemoryStore] and a SQLite-backed store.
package terms
