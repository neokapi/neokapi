package host

import (
	"context"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/gitauthor"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/terms/ktb"
)

// Who wrote what an import reads.
//
// The person who runs an import puts a file in force, and an agent often
// wrote it. The commit that holds the file says so in its trailers, so the
// import operation carries the file's authorship from git (gitauthor): the
// whole file's and, where it differs, each term's and each voice pattern's.
//
// A file outside git, or one whose history cannot be read, carries no
// authorship. A reader then takes the operation's actor as the author.

// importAuthorshipTimeout bounds the history read of one file. A read that
// takes longer leaves the file without authorship; the import goes on.
const importAuthorshipTimeout = 30 * time.Second

// importAuthorship reads who wrote one source from git and writes it onto
// the import's marker. Content memory and decision records carry no
// authorship: nobody reviews their entries one by one.
func importAuthorship(ctx context.Context, root string, src contextSource, out *contextop.ImportSource) {
	if out == nil || (src.kind != sourceKindTerms && src.kind != sourceKindVoice) {
		return
	}
	items, keys := importRowItems(root, src)
	ctx, cancel := context.WithTimeout(ctx, importAuthorshipTimeout)
	defer cancel()
	file, err := gitauthor.Resolve(ctx, src.path, items)
	if err != nil {
		// Untracked (gitauthor.ErrNotTracked), or git could not answer: the
		// importer is the author.
		return
	}
	out.WrittenBy = file.WrittenBy
	for k, a := range file.Rows {
		for _, key := range keys[k] {
			if out.Rows == nil {
				out.Rows = map[string]contextop.Authorship{}
			}
			out.Rows[key] = a
		}
	}
}

// importRowItems lists the items of a source whose authors are asked for,
// and for each the keys a reader looks it up by: every term of a concept,
// both sides of a word rule, and a voice pattern's regular expression. A
// file that does not parse lists none and is attributed as a whole.
func importRowItems(root string, src contextSource) ([]gitauthor.Item, map[string][]string) {
	keys := map[string][]string{}
	var items []gitauthor.Item
	add := func(texts ...string) {
		var held []string
		for _, t := range texts {
			if t != "" {
				held = append(held, t)
			}
		}
		if len(held) == 0 {
			return
		}
		id := strconv.Itoa(len(items))
		items = append(items, gitauthor.Item{Key: id, Texts: held})
		keys[id] = held
	}
	switch src.kind {
	case sourceKindTerms:
		f, err := rootpath.OpenRegular(root, src.path)
		if err != nil {
			return nil, nil
		}
		defer f.Close()
		file, err := ktb.Decode(f)
		if err != nil {
			return nil, nil
		}
		for _, c := range file.Concepts {
			texts := make([]string, 0, len(c.Terms))
			for _, t := range c.Terms {
				texts = append(texts, t.Text)
			}
			add(texts...)
		}
	case sourceKindVoice:
		data, err := rootpath.ReadFile(root, src.path)
		if err != nil {
			return nil, nil
		}
		file, err := coreprofile.ParseVoiceFile(data)
		if err != nil {
			return nil, nil
		}
		for _, r := range file.Terms {
			add(r.Term, r.Replacement)
		}
		if p := file.Profile; p != nil {
			for _, pat := range p.Style.ProhibitedPatterns {
				add(pat.Regex)
			}
			for _, pat := range p.Style.RequiredPatterns {
				add(pat.Regex)
			}
		}
	}
	return items, keys
}
