package host

import (
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/project"
)

// Folders of translated documents.
//
// A docs tree often holds its translations beside the originals: help/start.md
// and help/fr/start.md. `help/**/*.md` matches both, and a project that reads
// both counts every translation as an original. A folder is taken for a
// language's translations when its name is a language other than the source
// language, and one of these holds:
//
//   - The folder above it is one that holds nothing but languages (i18n/fr/).
//   - At least half of its files have an original: the same path without the
//     folder, or with the source language in its place (help/en/start.md).
//
// Some language names are also words, such as it, no and hr. A file every folder
// has, such as index.md or README.md, is therefore no evidence by itself:
// docs/it/index.md beside docs/index.md can be the page of the IT department.

// languageRoots are the folder names under which a language name is the name of
// a language.
var languageRoots = map[string]bool{
	"i18n": true, "l10n": true, "lang": true, "langs": true, "languages": true,
	"locale": true, "locales": true, "translations": true,
}

// commonStems are the names of files that any folder can have.
var commonStems = map[string]bool{"index": true, "_index": true, "readme": true}

// knownLanguages are the primary subtags of the languages kapi lists.
var knownLanguages = sync.OnceValue(func() map[string]bool {
	known := map[string]bool{}
	for _, l := range locale.WellKnownLocales() {
		known[primaryLanguage(l.Code)] = true
	}
	return known
})

// languageFolder reports whether a folder name is a language other than source,
// which is a primary subtag.
func languageFolder(name, source string) bool {
	name = strings.ToLower(name)
	lang := primaryLanguage(name)
	return localeLike.MatchString(name) && knownLanguages()[lang] && lang != source
}

// unlistedLanguage reports whether segments[i], which has the form of a language
// tag, stands where a language does: directly below a folder such as locales.
// kapi does not list every language, so the place is the evidence for the others.
func unlistedLanguage(segments []string, i int) bool {
	return i > 0 && languageRoots[strings.ToLower(segments[i-1])]
}

// translatedFolders returns the folders of files that hold translations, sorted.
// files are project-relative paths.
func translatedFolders(files []string, sourceLocale string) []string {
	source := primaryLanguage(sourceLocale)
	have := make(map[string]bool, len(files))
	sourceNames := map[string]bool{}
	for _, rel := range files {
		have[rel] = true
		for seg := range strings.SplitSeq(path.Dir(rel), "/") {
			if primaryLanguage(seg) == source && localeLike.MatchString(strings.ToLower(seg)) {
				sourceNames[seg] = true
			}
		}
	}

	type evidence struct{ files, paired, strong int }
	seen := map[string]*evidence{}
	for _, rel := range files {
		segments := strings.Split(rel, "/")
		for i, seg := range segments[:len(segments)-1] {
			if !languageFolder(seg, source) {
				continue
			}
			folder := path.Join(segments[:i+1]...)
			e := seen[folder]
			if e == nil {
				e = &evidence{}
				seen[folder] = e
			}
			e.files++
			if i > 0 && languageRoots[strings.ToLower(segments[i-1])] {
				e.paired++
				e.strong++
				continue
			}
			above, below := path.Join(segments[:i]...), path.Join(segments[i+1:]...)
			paired := have[path.Join(above, below)]
			for name := range sourceNames {
				paired = paired || have[path.Join(above, name, below)]
			}
			if paired {
				e.paired++
				if stem, _, _ := strings.Cut(path.Base(below), "."); strings.Contains(below, "/") || !commonStems[strings.ToLower(stem)] {
					e.strong++
				}
			}
		}
	}

	var out []string
	for folder, e := range seen {
		if e.strong > 0 && e.paired*2 >= e.files {
			out = append(out, folder)
		}
	}
	slices.Sort(out)
	return out
}

// folderOver returns the first of folders that rel lies in, and "" for none.
func folderOver(folders []string, rel string) string {
	for _, f := range folders {
		if strings.HasPrefix(rel, f+"/") {
			return f
		}
	}
	return ""
}

// excludedFrom returns a glob over each of folders that has a file which glob
// matches too.
func excludedFrom(glob string, folders, files []string) []string {
	var out []string
	for i, f := range folders {
		if folderOver(folders[:i], f) == "" && slices.ContainsFunc(files, func(rel string) bool {
			return strings.HasPrefix(rel, f+"/") && project.MatchGlob(glob, rel)
		}) {
			out = append(out, f+"/**")
		}
	}
	return out
}
