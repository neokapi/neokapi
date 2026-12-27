package passage

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Address names a place in a document: a block, one edition of it, and
// optionally the exact words inside that edition. The first three parts are a
// change.Ref, so an address with no words is the reference an operation takes,
// and any change.Ref is an address.
type Address struct {
	change.Ref
	// Words is the exact text addressed, as the edition reads with its inline
	// codes left out. Empty addresses the block whole.
	Words string
	// Occurrence chooses one of several places the edition says Words,
	// counting from 1 in reading order. Zero is the first.
	Occurrence int
}

// addressWire is the JSON shape of an Address.
type addressWire struct {
	Doc        string `json:"doc"`
	Block      string `json:"block,omitempty"`
	Edition    string `json:"edition,omitempty"`
	Words      string `json:"words,omitempty"`
	Occurrence int    `json:"occurrence,omitempty"`
}

// At is the address of an edition of a block with no words named.
func At(doc, block string, edition model.EditionKey) Address {
	return Address{Doc: doc, Block: block, Edition: edition}
}

// WholeBlock is a with its words left out.
func (a Address) WholeBlock() Address {
	return Address{Ref: a.Ref}
}

// MarshalJSON writes {"doc", "block", "edition", "words", "occurrence"},
// leaving out what the address does not name.
func (a Address) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(addressWire{
		Doc: a.Doc, Block: a.Block, Edition: a.EditionText(),
		Words: a.Words, Occurrence: a.Occurrence,
	})
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// UnmarshalJSON reads an address and passes over a field it does not know, so
// an older reader understands the answer of a newer one. A request is held to
// more (Request.UnmarshalJSON). The edition is parsed with
// model.ParseEditionKey.
func (a *Address) UnmarshalJSON(b []byte) error {
	return a.decode(b, false)
}

// strictAddress is an Address that refuses a field it does not know.
type strictAddress Address

// UnmarshalJSON reads the address of a request.
func (a *strictAddress) UnmarshalJSON(b []byte) error {
	return (*Address)(a).decode(b, true)
}

func (a *Address) decode(b []byte, strict bool) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if strict {
		dec.DisallowUnknownFields()
	}
	var w addressWire
	if err := dec.Decode(&w); err != nil {
		return err
	}
	k, err := model.ParseEditionKey(w.Edition)
	if err != nil {
		return fmt.Errorf("edition: %w", err)
	}
	*a = At(w.Doc, w.Block, k)
	a.Words, a.Occurrence = w.Words, w.Occurrence
	return nil
}

// Validate reports an address whose parts do not agree: words with no block to
// hold them, or an occurrence of no words. It returns a *change.Error with
// CodeInvalid naming the part at fault.
func (a Address) Validate() error {
	refuse := func(field, message string) error {
		return &change.Error{Code: change.CodeInvalid, Field: field, Message: message}
	}
	switch {
	case a.Doc == "":
		return refuse("doc", "name the document")
	case a.Words != "" && a.Block == "":
		return refuse("block", "give the block that contains the words")
	case a.Occurrence < 0:
		return refuse("occurrence", "an occurrence counts from 1")
	case a.Occurrence > 0 && a.Words == "":
		return refuse("words", "name the words the occurrence counts")
	}
	return nil
}
