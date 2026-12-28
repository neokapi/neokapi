package registry

// Unregister removes a format from the registry: its reader, its writer and its
// metadata. No detection returns it afterwards, and a format that reads another
// inside its own files (a subfilter, an archive entry) gets ErrUnknownFormat for
// it. A caller that reads files of an unknown origin builds a registry of its own
// and removes the formats it does not run on them.
func (r *FormatRegistry) Unregister(name FormatID) {
	name = r.resolveAlias(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.readers, name)
	delete(r.writers, name)
	delete(r.infos, name)
}
