package reconcile

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// Named is what a reader calls the blocks of one file, in document order.
type Named struct {
	Keys []string
	// Addresses are the names that read the same in a translation
	// (model.Block.StructuralAddress), each empty where the block has none, or
	// nil to pair without them.
	Addresses []string
	// Locale is the language of the file, empty when it is not known.
	Locale model.LocaleID
}

// Place pairs the blocks of a translated file with the blocks of its source by
// what the two files call them, and returns for each block of the file the
// index of its source block, or Lost. The strongest name answers first:
//
//   - The key.
//   - The key below the root, where all keys of each file sit under a root named
//     for its own language, as en: and de: in a Rails catalog.
//   - The address. A Markdown key is made of the headings above the block, which
//     a translation changes. The address gives each heading by its identity.
//   - With positional set, the place in the document, and only when both files
//     hold the same number of blocks. A file written from its source has the
//     same blocks in the same order. Two files of different lengths do not say
//     which block is the odd one.
func Place(source, file Named, positional bool) []int {
	byKey, byAddress := make(map[string]int, len(file.Keys)), make(map[string]int, len(file.Keys))
	for i, key := range slices.Backward(file.Keys) {
		byKey[key] = i
		if i < len(file.Addresses) && file.Addresses[i] != "" {
			byAddress[file.Addresses[i]] = i
		}
	}
	sourceRoot, fileRoot := keyRoot(source.Keys), keyRoot(file.Keys)
	rooted := sourceRoot != fileRoot && namesLocale(sourceRoot, source.Locale) && namesLocale(fileRoot, file.Locale)

	out := make([]int, len(file.Keys))
	for i := range out {
		out[i] = Lost
	}
	var unnamed []int
	for si, key := range source.Keys {
		i, ok := byKey[key]
		if !ok && rooted {
			i, ok = byKey[fileRoot+strings.TrimPrefix(key, sourceRoot)]
		}
		if !ok && si < len(source.Addresses) && source.Addresses[si] != "" {
			i, ok = byAddress[source.Addresses[si]]
		}
		if ok && out[i] == Lost {
			out[i] = si
		} else {
			unnamed = append(unnamed, si)
		}
	}
	if positional && len(source.Keys) == len(file.Keys) {
		for _, si := range unnamed {
			if out[si] == Lost {
				out[si] = si
			}
		}
	}
	return out
}

// keyRoot is the first segment every key starts with, ahead of a dot, or ""
// when they do not all share one.
func keyRoot(keys []string) string {
	root := ""
	for i, k := range keys {
		r, _, ok := strings.Cut(k, ".")
		if !ok || r == "" || (i > 0 && r != root) {
			return ""
		}
		root = r
	}
	return root
}

// namesLocale reports whether root, the first segment of a key, names locale
// l: its tag or its language, in any case, with - or _ between the parts.
func namesLocale(root string, l model.LocaleID) bool {
	if root == "" || l.IsEmpty() {
		return false
	}
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "-")) }
	r, tag := norm(root), norm(string(l))
	lang, _, _ := strings.Cut(tag, "-")
	return r == tag || r == lang
}
