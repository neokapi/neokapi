package contextop

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/workspace"
)

// The fields of a payload that checkShape knows by name, folded.
var (
	foldedActor      = foldKey("actor")
	foldedRecordedBy = foldKey("recorded_by")
	foldedImport     = foldKey("import")
	foldedRows       = foldKey("rows")
)

var (
	errNotObject     = errors.New("its payload is not a JSON object")
	errNamedTwice    = errors.New("its payload names one field twice")
	errActorSpelled  = errors.New("its payload spells the actor field another way")
	errNamesRecorder = errors.New("only the venue says who recorded an operation that another member decided")
)

// checkShape refuses a context operation whose payload is not one object that
// every reader reads the same way, whether it decodes the payload into a struct
// or looks a key up. No object of the payload may name a field twice, in any
// spelling Go's reader takes for one, and the actor is spelled as encode spells
// it. Who recorded an operation (Record.RecordedBy) is the venue's to say, so no
// payload names it.
//
// An error names no key: a key may be a text of the project's.
func checkShape(op workspace.Op) *AdmitError {
	if !strings.HasPrefix(op.Kind, OpKindPrefix) {
		return nil
	}
	refuse := func(reason RefusalReason, err error) *AdmitError {
		return &AdmitError{Reason: reason, Op: op.ID, Kind: op.Kind, Err: err}
	}
	// Valid holds the payload to one value, nested no deeper than the reader
	// goes.
	if !json.Valid(op.Payload) {
		return refuse(RefusedUnreadable, errNotObject)
	}
	tokens := json.NewDecoder(bytes.NewReader(op.Payload))
	tokens.UseNumber()
	var open []shapeLevel
	at := atPayload
	for {
		token, err := tokens.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return refuse(RefusedUnreadable, err)
		}
		if n := len(open); n > 0 && open[n-1].wantsKey {
			if key, ok := token.(string); ok {
				level := &open[n-1]
				folded := foldKey(key)
				if level.at == atPayload {
					if folded == foldedRecordedBy {
						return refuse(RefusedActor, errNamesRecorder)
					}
					if folded == foldedActor && key != "actor" {
						return refuse(RefusedUnreadable, errActorSpelled)
					}
				}
				seen := folded
				if level.at == atImportRows {
					seen = key
				}
				if level.keys[seen] {
					return refuse(RefusedUnreadable, errNamedTwice)
				}
				level.keys[seen], level.wantsKey = true, false
				at = level.at.under(folded)
				continue
			}
		}
		if len(open) == 0 && token != json.Delim('{') {
			return refuse(RefusedUnreadable, errNotObject)
		}
		switch token {
		case json.Delim('{'):
			open = append(open, shapeLevel{at: at, keys: map[string]bool{}, object: true, wantsKey: true})
			continue
		case json.Delim('['):
			open = append(open, shapeLevel{})
			at = atOther
			continue
		case json.Delim('}'), json.Delim(']'):
			open = open[:len(open)-1]
		}
		// A value ended: an object goes on with its next key.
		if n := len(open); n > 0 {
			open[n-1].wantsKey = open[n-1].object
			at = atOther
		}
	}
}

// shapeLevel is one object or list of a payload that checkShape has entered.
type shapeLevel struct {
	at       shapePlace
	object   bool
	keys     map[string]bool
	wantsKey bool
}

// shapePlace is where in a payload an object stands, as far as checkShape
// tells places apart.
type shapePlace int

const (
	atOther shapePlace = iota
	atPayload
	atImport
	// atImportRows is ImportSource.Rows, a map keyed by the text of an item.
	// Its keys are read as they are written, and two terms may differ in case
	// alone.
	atImportRows
)

// under is the place of the value that a folded key names.
func (p shapePlace) under(folded string) shapePlace {
	switch {
	case p == atPayload && folded == foldedImport:
		return atImport
	case p == atImport && folded == foldedRows:
		return atImportRows
	}
	return atOther
}

// foldKey maps the spellings of a key that Go's reader takes for one field to
// one string: each letter becomes the least of those it folds to, as in
// encoding/json.
func foldKey(key string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, key)
}
