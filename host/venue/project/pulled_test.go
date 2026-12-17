package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRecordPulled(t *testing.T) {
	fr := PulledFile{File: "faq/fr.json", Item: "faq/en.json", Language: "fr"}
	de := PulledFile{File: "faq/de.json", Item: "faq/en.json", Language: "de"}
	help := PulledFile{File: "help/fr.json", Item: "help/en.json", Language: "fr"}

	c := newEmptySyncCache()
	c.RecordPulled("main", []string{"fr", "de"}, []PulledFile{fr, de}, true)
	assert.Equal(t, []PulledFile{de, fr}, c.Pulled["main"])

	c.RecordPulled("main", []string{"fr"}, []PulledFile{help, fr}, false)
	assert.Equal(t, []PulledFile{de, fr, help}, c.Pulled["main"], "a pull of the changes adds what it wrote, once")

	c.RecordPulled("main", []string{"fr"}, []PulledFile{help}, true)
	assert.Equal(t, []PulledFile{de, help}, c.Pulled["main"],
		"a pull from the start replaces what was recorded for the languages it read")

	c.RecordPulled("feature", []string{"fr"}, nil, true)
	assert.NotContains(t, c.Pulled, "feature", "a stream with no file records nothing")
	c.RecordPulled("main", []string{"fr", "de"}, nil, true)
	assert.Empty(t, c.Pulled)
}

func TestMergeSyncCache_KeepsAnotherWritersPulledFiles(t *testing.T) {
	fr := PulledFile{File: "faq/fr.json", Item: "faq/en.json", Language: "fr"}
	read := newEmptySyncCache()
	held := read.Clone()
	held.RecordPulled("main", []string{"fr"}, []PulledFile{fr}, false)
	file := read.Clone()
	file.RecordPulled("feature", []string{"fr"}, []PulledFile{fr}, false)

	got := MergeSyncCache(read, held, file)
	assert.Equal(t, map[string][]PulledFile{"main": {fr}, "feature": {fr}}, got.Pulled)
}
