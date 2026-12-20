package event

// DataRetiredAlone marks an EventItemsRetired whose push wrote no content, so
// no EventPushCompleted announces it.
const DataRetiredAlone = "retired_alone"

// ChangesStreamContent reports whether ev says a push changed what a stream
// holds. A consumer that derives something from a stream's whole content
// (the context graph, the ship states) reads it, so it runs once per push: on
// the push's completion, or on the retirement when that is all the push did.
// A consumer that acts on new content reads EventPushCompleted alone.
func ChangesStreamContent(ev Event) bool {
	return ev.Type == EventPushCompleted ||
		(ev.Type == EventItemsRetired && ev.Data[DataRetiredAlone] == "true")
}
