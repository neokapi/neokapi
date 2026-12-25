package edit

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
)

// Linked is a text with links or pictures, as far as it says whether another
// text with the same words has other addresses.
type Linked struct {
	// Words is a digest of the text, the codes in it by id and type, and the
	// texts they hold. Two texts with the same digest differ in their addresses
	// at most.
	Words string `json:"words"`
	// Addresses is where each link leads and each picture comes from, in the
	// order of the codes' ids.
	Addresses []CodeAddress `json:"addresses"`
}

// CodeAddress is the address one code of a text holds.
type CodeAddress struct {
	// Code is the id of the code.
	Code    string `json:"code"`
	Address string `json:"address"`
	Picture bool   `json:"picture,omitempty"`
}

// maxLinkedAddress is the longest address LinkedText compares, in bytes. A
// longer one is a picture written into the text, and no place anything leads to.
const maxLinkedAddress = 2000

// LinkedText describes the links and pictures of runs. It returns false for a
// text that has none, for one where an id stands for codes that differ, and for
// one with an address longer than maxLinkedAddress.
func LinkedText(runs []model.Run) (Linked, bool) {
	if !slices.ContainsFunc(runs, func(r model.Run) bool { return r.Kind() != model.RunKindText }) {
		return Linked{}, false
	}
	codes, ok := codesIn(runs)
	if !ok {
		return Linked{}, false
	}
	addresses := codes.addresses()
	if len(addresses) == 0 || slices.ContainsFunc(addresses, func(a CodeAddress) bool { return len(a.Address) > maxLinkedAddress }) {
		return Linked{}, false
	}
	bare := make(map[string]inlineCode, len(codes.by))
	for id, c := range codes.by {
		bare[id] = c.bareWords()
	}
	sum := sha256.Sum256(model.CanonicalRunsJSON(writeCodes(runs, bare)))
	return Linked{Words: hex.EncodeToString(sum[:]), Addresses: addresses}, true
}

// AddressesIn is where the links and pictures of source lead, and those of
// answer, a translation of it: an entry for each entry of the source's. It
// returns false where the codes of the two do not pair up one to one.
func AddressesIn(source, answer []model.Run) (own, now []CodeAddress, ok bool) {
	was, okSource := codesIn(source)
	own = was.addresses()
	is, okAnswer := codesIn(answer)
	if len(own) == 0 || !okSource || !okAnswer || !was.pairs(is) {
		return own, nil, false
	}
	now = is.addresses()
	return own, now, slices.EqualFunc(own, now, func(a, b CodeAddress) bool { return a.Code == b.Code })
}

func (c inlineCodes) addresses() []CodeAddress {
	var out []CodeAddress
	for _, key := range slices.Sorted(maps.Keys(c.by)) {
		code := c.by[key]
		if to := code.wholeAddress(); to != "" {
			_, id, _ := strings.Cut(key, ":")
			out = append(out, CodeAddress{Code: id, Address: to, Picture: strings.HasPrefix(code.typ(), "media:")})
		}
	}
	return out
}

// writtenAddress finds the address in the bytes of a code, once the entities in
// them are read.
var writtenAddress = regexp.MustCompile(`https?://[^\s"'<>()\\]+`)

// wholeAddress is address as a reader follows it. The one in a code's own bytes
// ends where its file escapes a character, and here it goes on.
func (c inlineCode) wholeAddress() string {
	key, address := c.address()
	if key != "" || address == "" {
		return address
	}
	return writtenAddress.FindString(html.UnescapeString(c.data()))
}

// bareWords is c without its bytes and its address: what is left is its id, its
// type and the texts it holds, which are words of the text it stands in.
func (c inlineCode) bareWords() inlineCode {
	words := c.words()
	attrs := map[string]string{model.AttrAlt: words[0], model.AttrTitle: words[1]}
	switch {
	case c.ph != nil:
		ph := &model.PlaceholderRun{ID: c.ph.ID, Type: c.ph.Type, Attrs: attrs}
		if v := c.variables(); len(v) > 0 {
			ph.Data = partjoin.NUL(v...)
		}
		return inlineCode{ph: ph}
	case c.sub != nil:
		return inlineCode{sub: &model.SubRun{ID: c.sub.ID}}
	}
	var bare inlineCode
	if c.open != nil {
		bare.open = &model.PcOpenRun{ID: c.open.ID, Type: c.open.Type, Attrs: attrs}
	}
	if c.close != nil {
		bare.close = &model.PcCloseRun{ID: c.close.ID, Type: c.close.Type}
	}
	return bare
}
