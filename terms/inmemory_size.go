package terms

import (
	"reflect"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Size is about how many bytes the concepts of the store take, with the lists
// LookupAll keeps once it has been asked in every language.
func (tb *InMemoryStore) Size() int {
	tb.mu.RLock()
	defer tb.mu.RUnlock()
	size := cap(tb.concepts) * sizeOf[termtypes.Concept]()
	for _, c := range tb.concepts {
		// Its place in byID, whose table is half empty at times.
		size += 2 * (sizeOf[string]() + sizeOf[int]())
		size += textSize(c.ID, c.ProjectID, c.Domain, c.Definition, string(c.Source)) + tableSize(c.Properties)
		size += cap(c.Terms) * sizeOf[termtypes.Term]()
		for _, t := range c.Terms {
			// Its places in the list and in the index, which holds each form.
			size += sizeOf[LocaleTerm]() + (1+len(t.Forms))*sizeOf[[2]int32]()
			size += textSize(t.Text, string(t.Locale), string(t.Status), t.PartOfSpeech, t.Gender, t.Note)
			size += cap(t.Forms)*sizeOf[string]() + textSize(t.Forms...)
			if t.Validity != nil {
				size += sizeOf[graph.Validity]() + 2*sizeOf[time.Time]() + tableSize(t.Validity.Tags)
			}
		}
	}
	return size
}

func sizeOf[T any]() int { return int(reflect.TypeFor[T]().Size()) }

// textSize is what the bytes of strings take, which are allocated in steps of
// sixteen.
func textSize(texts ...string) (size int) {
	for _, s := range texts {
		size += (len(s) + 15) &^ 15
	}
	return size
}

// tableSize is what a map takes, which has room for eight entries at the least.
func tableSize(m map[string]string) int {
	if m == nil {
		return 0
	}
	size := sizeOf[[6]int]() + max(len(m), 8)*2*sizeOf[string]()
	for k, v := range m {
		size += textSize(k, v)
	}
	return size
}
