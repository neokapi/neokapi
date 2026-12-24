package store

// SourceTextQuery names the source texts EachSourceText reads.
type SourceTextQuery struct {
	ProjectID string
	// Stream is the stream to read. Empty is the default one.
	Stream string
	// Items are the items to read, every one when nil.
	Items []string
}

// SourceText is the source text of one block, with what addresses it.
type SourceText struct {
	ItemName string
	ID       string
	SourceID string
	Name     string
	// Text is the source as model.RunsText reads it.
	Text string
}
