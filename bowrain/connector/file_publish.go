package connector

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/safeio"
)

// A translation is written into a document of the repository, never built from
// what the project stores. The document is read again where it stands, each
// translation goes to the text it was made for, and the writer puts back
// everything else byte for byte, as kapi pull writes a file.
//
// The document is the source at DocumentTranslation.Source. A catalog whose
// source the repository does not hold is updated in the translation it holds,
// by key. A translation with neither is left out and reported.

// Publish writes the translations the directory has a document for.
func (c *FileConnector) Publish(ctx context.Context, docs []platconn.DocumentTranslation, _ platconn.PublishOptions) (platconn.PublishReport, error) {
	var report platconn.PublishReport
	leave := func(path string, reason platconn.LeftOutReason, texts int) {
		report.LeftOut = append(report.LeftOut, platconn.LeftOut{Path: path, Reason: reason, Texts: texts})
	}

	// What each translation is made from is settled for all of them before the
	// first is written, so a file written here is never the reason to write
	// another.
	var ready []*translationWrite
	at := map[string]*translationWrite{} // the writes that take another language
	for _, doc := range docs {
		w, reason, err := c.planWrite(doc)
		if err != nil {
			return report, fmt.Errorf("publish %s: %w", doc.Path, err)
		}
		if reason != "" {
			leave(doc.Path, reason, 0)
			continue
		}
		if one := at[w.to]; one != nil && one.from == w.from && one.format == w.format {
			one.docs = append(one.docs, doc)
			continue
		}
		ready = append(ready, &w)
		if w.multilingual {
			at[w.to] = &w
		}
	}

	for _, w := range ready {
		path := w.docs[0].Path
		content, left, err := c.render(ctx, w)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return report, cerr
			}
			slog.WarnContext(ctx, "publish: a translation could not be written into its document",
				"document", w.docs[0].Source, "translation", path, "format", w.format, "error", err)
			leave(path, platconn.LeftOutUnreadable, 0)
			continue
		}
		if content != nil && !c.holds(w.to, content) {
			err := c.publishFile(w.to, content)
			if _, link := errors.AsType[*rootpath.LinkError](err); link {
				leave(path, platconn.LeftOutLink, 0)
				continue
			}
			if err != nil {
				return report, fmt.Errorf("publish %s: %w", path, err)
			}
			report.Files++
		}
		for _, l := range left {
			leave(path, l.Reason, l.Texts)
		}
	}
	slices.SortStableFunc(report.LeftOut, func(a, b platconn.LeftOut) int { return cmp.Compare(a.Path, b.Path) })
	report.Outcome = platconn.PublishUnchanged
	if report.Files > 0 {
		report.Outcome = platconn.PublishUpdated
	}
	return report, nil
}

// translationWrite is one translation of a document with the files it is read
// from and written to. A file of a multilingual format takes the document in
// every language that goes there.
type translationWrite struct {
	docs         []platconn.DocumentTranslation
	format       registry.FormatID
	multilingual bool
	// from is the document the translation is written into, and to the file it
	// is written to. They are one file for a translation updated inPlace.
	from, to string
	inPlace  bool
	// spelled is how the files name the language of the translation, as fr-FR
	// for fr, and empty where neither of them does.
	spelled model.LocaleID
}

// planWrite finds the document a translation is written into. It answers a
// reason when the directory has none, and an error for a translation whose own
// path leads out of the directory.
func (c *FileConnector) planWrite(doc platconn.DocumentTranslation) (translationWrite, platconn.LeftOutReason, error) {
	w := translationWrite{docs: []platconn.DocumentTranslation{doc}, format: registry.FormatID(doc.Format)}
	w.multilingual = c.formatRegistry.HoldsEveryLanguage(w.format)
	// The path is content the connector is delivering, not a location the
	// connector chose, so it decides the write target only within the root.
	to, err := c.resolve(doc.Path)
	if err != nil {
		return w, "", err
	}
	w.to = to

	source, sourceErr := c.document(doc.Source)
	if sourceErr == nil {
		w.from = source
		return c.intoFile(w)
	}
	if !errors.Is(sourceErr, fs.ErrNotExist) {
		return w, platconn.LeftOutUnreadable, nil
	}
	_, err = c.document(doc.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return w, platconn.LeftOutNotHere, nil
	case err != nil:
		return w, platconn.LeftOutUnreadable, nil
	case !c.formatRegistry.NamesBlocksByKey(w.format):
		return w, platconn.LeftOutNeedsDocument, nil
	}
	w.from, w.inPlace = to, true
	return c.intoFile(w)
}

// intoFile lets a write through when its target is a file of its own, or none
// yet. A link is where the repository's own people keep another file under this
// name, and writing through it would change that one.
func (c *FileConnector) intoFile(w translationWrite) (translationWrite, platconn.LeftOutReason, error) {
	err := rootpath.CheckNoLink(c.basePath, w.to)
	if _, link := errors.AsType[*rootpath.LinkError](err); link {
		return w, platconn.LeftOutLink, nil
	}
	return w, "", err
}

// document is the path of a file the directory holds: a regular one, inside
// the directory, at a path relative to it. A path that is absolute or leads out
// is refused, so what a project stores cannot name a file of the host.
func (c *FileConnector) document(rel string) (string, error) {
	abs, err := c.resolve(rel)
	if err != nil {
		return "", err
	}
	if _, err := c.contentFile(abs); err != nil {
		return "", err
	}
	return abs, nil
}

// render writes the translation into its document and returns the file, nil
// where there is nothing to write. left is what it left out, by reason.
func (c *FileConnector) render(ctx context.Context, w *translationWrite) (content []byte, left []platconn.LeftOut, err error) {
	reader, writer, err := c.pair(w.format)
	if err != nil {
		return nil, nil, err
	}
	defer reader.Close()
	// The skeleton is what the writer puts the rest of the document back from.
	// A format with none could only be built anew from its texts.
	skeleton, err := format.NewWiredSkeleton(reader, writer)
	if err != nil {
		return nil, nil, err
	}
	if skeleton == nil {
		return nil, nil, fmt.Errorf("a %s document can't be written back into itself", w.format)
	}
	defer skeleton.Close()

	if !w.multilingual {
		if ok, err := c.nameLanguage(w, reader); err != nil {
			return nil, nil, err
		} else if !ok {
			return nil, []platconn.LeftOut{{Reason: platconn.LeftOutOtherLanguage}}, nil
		}
	}
	original, err := c.fileContent(w.from)
	if err != nil {
		return nil, nil, err
	}
	parts, blocks, encoding, err := readDocument(ctx, reader, w, w.from, original)
	if err != nil {
		return nil, nil, err
	}
	if w.multilingual && w.to != w.from {
		if err := c.keepLanguages(ctx, w, blocks); err != nil {
			return nil, nil, err
		}
	}
	written := 0
	for _, doc := range w.docs {
		n, reason, missed := c.translate(w, doc, parts, blocks)
		written += n
		if i := slices.IndexFunc(left, func(l platconn.LeftOut) bool { return l.Reason == reason }); i >= 0 {
			left[i].Texts += missed
		} else if reason != "" {
			left = append(left, platconn.LeftOut{Reason: reason, Texts: missed})
		}
	}
	if written == 0 {
		return nil, left, nil
	}

	content, err = writeDocument(ctx, writer, w, original, encoding, parts)
	return content, left, err
}

// writeDocument is the document original with the translations its parts hold,
// in the encoding it was read in.
func writeDocument(ctx context.Context, writer format.DataFormatWriter, w *translationWrite, original []byte, encoding string, parts []*model.Part) ([]byte, error) {
	if setter, ok := writer.(format.OriginalContentSetter); ok {
		setter.SetOriginalContent(original)
	}
	format.WriteInLanguage(writer, w.docs[0].Locale, w.spelled)
	if encoding != "" {
		writer.SetEncoding(encoding)
	}
	var out bytes.Buffer
	if err := writer.SetOutputWriter(&out); err != nil {
		return nil, fmt.Errorf("set output: %w", err)
	}
	stream := make(chan *model.Part, len(parts))
	for _, p := range parts {
		stream <- p
	}
	close(stream)
	if err := errors.Join(writer.Write(ctx, stream), writer.Close()); err != nil {
		return nil, fmt.Errorf("write document: %w", err)
	}
	return out.Bytes(), nil
}

func (c *FileConnector) pair(id registry.FormatID) (format.DataFormatReader, format.DataFormatWriter, error) {
	writer, err := c.formatRegistry.NewWriter(id)
	if err != nil {
		return nil, nil, fmt.Errorf("create writer for %s: %w", id, err)
	}
	reader, err := c.formatRegistry.NewReader(id)
	if err != nil {
		return nil, nil, fmt.Errorf("create reader for %s: %w", id, err)
	}
	return reader, writer, nil
}

// translate gives the blocks of a document one of its languages, and answers how
// many got one. reason says what was left out, and missed how many translations
// a file updated in place has no use for.
func (c *FileConnector) translate(w *translationWrite, doc platconn.DocumentTranslation, parts []*model.Part, blocks []*model.Block) (written int, reason platconn.LeftOutReason, missed int) {
	if !w.multilingual && !inLanguage(parts, doc.Locale, doc.SourceLocale) {
		return 0, platconn.LeftOutOtherLanguage, 0
	}
	if !w.inPlace {
		if _, written = translateDocument(doc, blocks, c.formatRegistry.NamesBlocksByKey(w.format)); written == 0 {
			reason = platconn.LeftOutOtherText
		}
		return written, reason, 0
	}
	info := c.formatRegistry.FormatInfo(w.format)
	written, missed = translateByKey(doc, blocks, info != nil && info.HoldsTranslations())
	if written == 0 || missed > 0 {
		reason = platconn.LeftOutPartly
	}
	return written, reason, missed
}

// keepLanguages gives the texts of a document the translations that the file
// they go to holds already. A text is known by its words, and one whose words
// the document has changed since by its name, as it is in a file updated in
// place.
func (c *FileConnector) keepLanguages(ctx context.Context, w *translationWrite, blocks []*model.Block) error {
	reader, writer, err := c.pair(w.format)
	if err != nil {
		return err
	}
	defer reader.Close()
	if skeleton := format.NewWiredReadSkeleton(reader, writer); skeleton != nil {
		defer skeleton.Close()
	}
	held, err := c.fileContent(w.to)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no language yet
	}
	if err != nil {
		return err
	}
	_, there, _, err := readDocument(ctx, reader, w, w.to, held)
	if err != nil {
		return err
	}
	priors := make([]reconcile.Prior, len(there))
	byKey := make(map[string]*model.Block, len(there))
	for i, b := range there {
		id, key := model.ComputeIdentity(b), strconv.Itoa(i)
		priors[i] = reconcile.Prior{Key: key, Scope: w.docs[0].Source, ContentHash: id.ContentHash, ContextHash: id.ContextHash}
		byKey[key] = b
	}
	for _, r := range reconcile.Blocks(w.docs[0].Source, w.docs[0].Source, blocks, priors) {
		h := byKey[r.Key]
		if h == nil || r.Kind == reconcile.Edited && (h.Name == "" || h.Name != r.Block.Name) {
			continue // a place alone does not say which text it was
		}
		format.KeepTranslations(r.Block, h, "")
	}
	return nil
}

// fileContent is the content of the file at path. A link that leads out of the
// directory, a device or a FIFO is refused.
func (c *FileConnector) fileContent(path string) ([]byte, error) {
	f, err := c.openContent(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(safeio.DefaultBudget().Reader(f))
}

// readDocument reads original, the content of the document at path, as a fetch
// reads it, with the skeleton the writer needs. encoding is the one its byte
// order mark names, empty for a document without one.
func readDocument(ctx context.Context, reader format.DataFormatReader, w *translationWrite, path string, original []byte) (parts []*model.Part, blocks []*model.Block, encoding string, err error) {
	raw := &model.RawDocument{
		URI:          path,
		FormatID:     string(w.format),
		SourceLocale: w.docs[0].SourceLocale,
		Reader:       io.NopCloser(bytes.NewReader(original)),
		ReaderAt:     bytes.NewReader(original),
		Size:         int64(len(original)),
	}
	if w.to == w.from || !w.spelled.IsEmpty() {
		// What the file holds is the translation. A bilingual catalog may not
		// name its language, or name its source language, or spell it
		// otherwise, and its texts are filed under this one.
		raw.TargetLocale = w.docs[0].Locale
	}
	if err := format.OpenDocument(ctx, reader, raw); err != nil {
		return nil, nil, "", fmt.Errorf("open document: %w", err)
	}
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			return nil, nil, "", fmt.Errorf("read document: %w", pr.Error)
		}
		if pr.Part == nil {
			continue
		}
		parts = append(parts, pr.Part)
		if b, ok := pr.Part.Resource.(*model.Block); ok && pr.Part.Type == model.PartBlock {
			blocks = append(blocks, b)
		}
	}
	return parts, blocks, raw.Encoding, nil
}

// nameLanguage reads which language the document of w and the file the
// translation goes to name for their translations, and answers false when that
// is another one than the translation's. A template can name the source language. A bilingual format has one language to
// a file, so a translation has no place there: the writer would label it as the
// other language, or put it over the translations there. The file that is
// written keeps its own spelling of the language.
func (c *FileConnector) nameLanguage(w *translationWrite, reader format.DataFormatReader) (bool, error) {
	doc := w.docs[0]
	from, err := c.languagesOf(reader, w.from)
	if err != nil {
		return false, err
	}
	spelled, other := format.SpellingOf(doc.Locale, doc.SourceLocale, from)
	if len(other) > 0 {
		return false, nil
	}
	if w.to != w.from {
		to, err := c.languagesOf(reader, w.to)
		if err != nil {
			return false, err
		}
		there, other := format.SpellingOf(doc.Locale, doc.SourceLocale, to)
		if len(other) > 0 {
			return false, nil
		}
		if !there.IsEmpty() {
			spelled = there
		}
	}
	w.spelled = spelled
	return true, nil
}

// languagesOf are the languages the file at path names for its translations,
// and none when there is no file, or something else in its place, which a read
// and a write refuse. A file it can't read for them, as one over the limit of a
// read, is an error: it can hold any language.
func (c *FileConnector) languagesOf(reader format.DataFormatReader, path string) ([]model.LocaleID, error) {
	f, err := c.openContent(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, rootpath.ErrNotRegular) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return format.NamedTranslationLanguages(reader, &model.RawDocument{URI: path, Reader: io.NopCloser(f)})
}

// inLanguage reports whether the translations a file holds, if it holds any,
// are into language. The ones into source are a template's own texts again.
func inLanguage(parts []*model.Part, language, source model.LocaleID) bool {
	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if ok && slices.ContainsFunc(b.TargetLocales(), func(l model.LocaleID) bool {
			return !format.SameLanguage(l, language) && !format.SameLanguage(l, source)
		}) {
			return false
		}
	}
	return true
}

// translateDocument gives each text of a document read again its translation,
// and answers how many got one, and the key the project holds each text under,
// empty for one it doesn't know. A text is known by its words, so one the
// repository has changed since keeps the language of the document. The same
// words twice keep the two keys the project holds them under, in the order the
// document reads. Where the repository has more or fewer of them than the
// project, and their translations differ, they keep the language of the document
// too. keyed is reconcile.Document's.
func translateDocument(doc platconn.DocumentTranslation, blocks []*model.Block, keyed bool) (known map[*model.Block]string, written int) {
	priors := make([]reconcile.Prior, 0, len(doc.Texts))
	texts := make(map[string]platconn.TranslatedText, len(doc.Texts))
	for i, t := range doc.Texts {
		prior := reconcile.Prior{
			Key: t.Key, Scope: doc.Source, ContentHash: t.ContentHash, ContextHash: t.ContextHash,
			Decided: string(model.CanonicalRunsJSON(t.Translation)),
		}
		if doc.Ordered {
			prior.Place = i + 1
		}
		priors = append(priors, prior)
		texts[t.Key] = t
	}
	document := reconcile.Document{Path: doc.Source, Blocks: blocks, Keyed: keyed}
	known = make(map[*model.Block]string, len(blocks))
	for _, r := range document.Resolve(doc.Source, priors) {
		t, held := texts[r.Key]
		if !held || r.Kind != reconcile.Unchanged && r.Kind != reconcile.Moved {
			continue
		}
		known[r.Block] = r.Key
		if len(t.Translation) == 0 || !r.Block.Translatable {
			continue
		}
		if runs, ok := translationInto(r.Block, t, doc.Locale); ok {
			r.Block.SetTargetRuns(doc.Locale, runs)
			written++
		}
	}
	return known, written
}

// translationInto is the translation t as text, a text of the file with the
// same words, takes it. A link, an image or another inline code belongs to the
// file and not to the words, so the translation takes over the file's own
// (edit.WithCodesOf). Where the file holds the very codes the translation was
// made with, the translation is written as it is, with what a person changed in
// them on purpose. It answers false for a text with other codes.
func translationInto(text *model.Block, t platconn.TranslatedText, language model.LocaleID) ([]model.Run, bool) {
	own := text.SourceRuns()
	if bytes.Equal(model.CanonicalRunsJSON(edit.CodesOnly(own)), model.CanonicalRunsJSON(t.Codes)) {
		return t.Translation, true
	}
	runs, _, ok := edit.WithCodesOf(own, t.Codes, t.Translation, language)
	return runs, ok
}

// translateByKey gives each entry of a translation catalog the translation of
// its key, and answers how many got one and how many translations it left: the
// file has no entry of that key, or more than one, or nothing says that the
// translation was made for the present text. An entry with no translation here
// keeps what the file holds. bilingual says that each entry names its source
// text too, which then has to be the one translated, and whose inline codes the
// translation takes over. Any other entry holds a translation and nothing of
// its source, so the new one goes in as it was made.
func translateByKey(doc platconn.DocumentTranslation, blocks []*model.Block, bilingual bool) (written, missed int) {
	entries := make(map[string]*model.Block, len(blocks))
	for _, b := range blocks {
		if _, twice := entries[b.Name]; twice {
			entries[b.Name] = nil
			continue
		}
		entries[b.Name] = b
	}
	for _, t := range doc.Texts {
		if len(t.Translation) == 0 {
			continue
		}
		entry := entries[t.Name]
		runs, ok := t.Translation, t.Name != "" && entry != nil && t.Current
		if ok && bilingual {
			ok = model.ComputeIdentity(entry).ContentHash == t.ContentHash
			if ok {
				runs, ok = translationInto(entry, t, doc.Locale)
			}
		}
		if !ok {
			missed++
			continue
		}
		entry.SetTargetRuns(doc.Locale, runs)
		written++
	}
	return written, missed
}

// holds reports whether the file is there with this content. One that can't be
// read is replaced, which refuses it where the path is a link.
func (c *FileConnector) holds(path string, content []byte) bool {
	f, err := rootpath.OpenRegularNoLink(c.basePath, path)
	if err != nil {
		return false
	}
	defer f.Close()
	there, err := io.ReadAll(io.LimitReader(f, int64(len(content))+1))
	return err == nil && bytes.Equal(there, content)
}
