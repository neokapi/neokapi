package source

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A projection is a translation whose file is in another format than its
// source, or one no collection claims (pullsAnEdition). Its writer writes the
// file whole, from the source and the translations it is given, while a pull
// is sent only what changed since the last one. So the pull takes the
// translations it was not sent from the last known ones, and keeps what the
// file holds for a text neither has a translation to write for.

// projection is the translation of one item into one language, as a file its
// writer writes whole.
type projection struct {
	source, out, format, locale string
	// targets are the translations the server is known to hold, by match key,
	// and brought the ones of them this pull was sent.
	targets, brought map[string][]model.Run
	// anew writes the file as if none stood there: a pull of a release tag or
	// a bundle, whose files are the same on every machine.
	anew bool
	// spelled is how the file p replaces names locale (projectedLanguage).
	spelled model.LocaleID

	gate  *pullGateFor
	media []MediaReplacement
}

// leftAsItIs says why a projection cannot be written without losing a
// translation its file holds, or may hold.
type leftAsItIs string

func (e leftAsItIs) Error() string { return string(e) }

// mayHold is the reason for a file nothing can be read back from while the
// gate holds back the translations of blocks.
func mayHold(blocks []string) leftAsItIs {
	return leftAsItIs("its blocks cannot be read back, and it may contain an earlier translation of " + blockList(blocks) + ", which the pull does not write")
}

// leave refuses every translation this pull brought for file, which stays as
// it is for why, so that the next pull tries them again.
func (p projection) leave(file string, why leftAsItIs) []refusedEdition {
	refused := slices.Clone(p.gate.held)
	for _, match := range slices.Sorted(maps.Keys(p.brought)) {
		if !slices.ContainsFunc(refused, func(r refusedEdition) bool { return r.match == match }) {
			refused = append(refused, refusedEdition{match: match, block: p.name(match),
				left: fmt.Sprintf("%s was left as it is: %v", file, why)})
		}
	}
	return refused
}

// name is what the pull calls the text with a match key.
func (p projection) name(match string) string { return cmp.Or(p.gate.blocks[match], match) }

// projectedText is what a projection writes for one text of the source. Texts
// that share a match key (a key a JSON file holds twice) and differ in their
// source are texts of their own.
type projectedText struct {
	match string
	// own says that the served block with the match key is this text
	// (pullGateFor.find).
	own bool
	// source is the text as this checkout reads it, and runs the translation
	// to write for it, nil where the file gets the source.
	source, runs []model.Run
	// hold is why the gate held back the translation the server has. sent
	// says that this pull brought runs, and kept that runs is what the file
	// holds.
	hold       *gateHold
	sent, kept bool
}

// written is what the file gets for the text.
func (t *projectedText) written() []model.Run {
	if t.runs != nil {
		return t.runs
	}
	return t.source
}

// projectedKey is a text of a projection: its match key and its source
// (runsKey).
type projectedKey struct{ match, source string }

// projectedTexts are the texts of a projection, in the order the source holds
// them.
type projectedTexts struct {
	all   []*projectedText
	byKey map[projectedKey]*projectedText
	// places counts the blocks of the source with a match key.
	places map[string]int
}

// give returns the translation p writes for the block b of the source, nil for
// a text that keeps its source. The gate measures it against that block, once.
func (x *projectedTexts) give(p projection, b *model.Block) []model.Run {
	match, own := p.gate.find(b)
	key := projectedKey{match, runsKey(b.SourceRuns())}
	if t, seen := x.byKey[key]; seen {
		return t.runs
	}
	t := &projectedText{match: match, own: own, source: b.SourceRuns()}
	if target, known := p.targets[match]; known {
		_, brought := p.brought[match]
		t.runs, t.hold = p.gate.admit(match, b, target)
		t.sent = brought && t.hold == nil
	}
	x.byKey[key], x.all = t, append(x.all, t)
	return t.runs
}

// settle ends the first read of the source: it records each translation this
// pull brought and the gate held back, once. A text that is near a served block
// another text is (pullGateFor.find) has no translation on the server, and
// nothing of it is held.
func (x *projectedTexts) settle(p projection) {
	owned, told := map[string]bool{}, map[string]bool{}
	for _, t := range x.all {
		owned[t.match] = owned[t.match] || t.own
	}
	for _, t := range x.all {
		if t.hold != nil && !t.own && owned[t.match] {
			t.hold = nil
		}
		if _, brought := p.brought[t.match]; brought && t.hold != nil && !told[t.match] {
			told[t.match] = true
			p.gate.hold(t.match, t.hold)
		}
	}
}

// readsBack reports whether a file that names its texts says which one t is: t
// has a name, and no other text of the source has it.
func (x *projectedTexts) readsBack(t *projectedText) bool {
	return strings.HasPrefix(t.match, namedMatch) && x.places[t.match] == 1
}

// names are what the pull calls the texts of texts, each once, in order.
func (p projection) names(texts []*projectedText) []string {
	var out []string
	for _, t := range texts {
		out = append(out, p.name(t.match))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// pullProjection writes p and reports whether the file changed. A text whose
// translation this pull did not bring, or holds back, keeps what the file
// holds for it. Where that cannot be told, because the format cannot be read
// or does not name its texts as the source does, the file is written from the
// last known translations. It stays as it is, with a leftAsItIs error, when
// one of those is held back, and when the file itself does not read.
func (c *Connector) pullProjection(ctx context.Context, p projection) (bool, error) {
	texts := &projectedTexts{byKey: map[projectedKey]*projectedText{}, places: map[string]int{}}
	first := true
	give := func(b *model.Block) []model.Run {
		if first {
			match, _ := p.gate.find(b)
			texts.places[match]++
		}
		return texts.give(p, b)
	}

	// The translated file commits through the file home a flow commits
	// through: staged beside the destination, renamed under its lock, and only
	// while the destination still holds what it held when the write began.
	home := filehome.New(nil, filehome.Options{Root: c.project.Root})
	if c.app != nil {
		home = c.app.FlowHome(c.project.Root)
	}
	before, err := home.Digest(p.out)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", p.out, err)
	}
	if p.spelled, err = c.projectedLanguage(home, p); err != nil {
		return false, err
	}
	var made bytes.Buffer
	if err := c.renderProjection(ctx, p, give, &made); err != nil {
		return false, err
	}
	first = false
	texts.settle(p)
	file, err := readInRoot(c.project.Root, p.out)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !escapes(err):
		// There is no earlier file to keep anything of.
	case err != nil:
		return false, fmt.Errorf("read %s: %w", p.out, err)
	case p.anew:
		if bytes.Equal(made.Bytes(), file) {
			return false, nil
		}
	default:
		kept, err := c.keepProjected(ctx, p, texts, made.Bytes(), file)
		if err != nil {
			return false, err
		}
		if kept {
			made.Reset()
			if err := c.renderProjection(ctx, p, give, &made); err != nil {
				return false, err
			}
			if lost := c.lostProjected(ctx, p, texts, made.Bytes()); len(lost) > 0 {
				return false, leftAsItIs("its text for " + blockList(lost) + " cannot be written again as it is")
			}
		}
		if bytes.Equal(made.Bytes(), file) {
			return false, nil
		}
	}
	produced, err := home.Produce(ctx, p.out, before, func(w io.Writer) error {
		_, err := w.Write(made.Bytes())
		return err
	})
	if err != nil {
		return false, err
	}
	defer func() { _ = produced.Release() }()
	return true, produced.Commit(ctx)
}

// projectedLanguage is how the file that p replaces names its language, and
// empty where it does not. A file that holds translations into another language
// stays as it is, with a leftAsItIs error.
func (c *Connector) projectedLanguage(home *filehome.Home, p projection) (model.LocaleID, error) {
	if c.app != nil {
		// The project can name the file for another of its languages too.
		pctx := coreproj.NewProjectContext(&c.project.Recipe.KapiProject, c.project.RecipePath())
		if rel, err := filepath.Rel(pctx.ProjectDir, p.source); err == nil {
			source := filepath.ToSlash(rel)
			if item, _, ok := pctx.Project.ItemForPath(source); ok && item.Target != "" {
				if err := c.app.CheckTargetLanguage(pctx, &item, source, p.out, model.LocaleID(p.locale)); err != nil {
					var other interface{ Reason() string }
					if errors.As(err, &other) {
						return "", leftAsItIs("it " + other.Reason())
					}
					return "", err
				}
			}
		}
	}
	reader, err := c.formatReg.NewReader(c.formatReg.WriterFormatFor(registry.FormatID(p.format), p.source, p.out))
	if err != nil {
		return "", nil //nolint:nilerr // a format that is only written, as a compiled catalog
	}
	defer reader.Close()
	spelled, err := home.CheckLanguage(p.out, reader, c.sourceLanguage(), model.LocaleID(p.locale))
	if other, ok := errors.AsType[*format.OtherLanguageError](err); ok {
		return "", leftAsItIs("it " + other.Reason())
	}
	if p.anew {
		spelled = ""
	}
	return spelled, err
}

// keepProjected gives each text this pull has no translation for what file,
// the projection as it stands, holds for it. made is the projection as it
// would be written without them. It reports whether a text changed.
//
// A text is found in the file by its name, which has to stand once in the
// source and once in the file. The name counts only where made, read back,
// holds under it what was written for the text, which says that the format
// keeps the name and the text both.
func (c *Connector) keepProjected(ctx context.Context, p projection, texts *projectedTexts, made, file []byte) (bool, error) {
	var open, held []*projectedText
	for _, t := range texts.all {
		if !t.sent {
			open = append(open, t)
		}
		if t.hold != nil {
			held = append(held, t)
		}
	}
	if len(open) == 0 {
		return false, nil
	}
	fresh, err := c.readProjected(ctx, p, made)
	if err != nil {
		// The format cannot be read, as a compiled catalog cannot.
		if len(held) > 0 {
			return false, mayHold(p.names(held))
		}
		return false, nil
	}
	was, err := c.readProjected(ctx, p, file)
	if err != nil {
		return false, leftAsItIs("it cannot be read: " + termtext.Error(err))
	}
	kept := false
	var untold, same []*projectedText
	for _, t := range open {
		now, is := fresh[t.match]
		if !texts.readsBack(t) || !is || now.twice || !sameProjected(now.runs, t.written()) || was[t.match].twice {
			if t.hold != nil {
				untold = append(untold, t)
			}
			continue
		}
		holds := was[t.match].runs
		if !hasText(holds) || sameProjected(holds, t.source) || sameProjected(holds, t.written()) {
			continue
		}
		t.runs, t.kept, kept = holds, true, true
		if t.hold.lagsBehind() && sameProjected(holds, p.targets[t.match]) {
			same = append(same, t)
		}
	}
	if len(untold) > 0 {
		return false, mayHold(p.names(untold))
	}
	for _, t := range same {
		p.gate.inFile(t.match)
	}
	return kept, nil
}

// lostProjected names the texts made, read back, holds something else for than
// what was kept of the file. The writer could not write those as they were.
func (c *Connector) lostProjected(ctx context.Context, p projection, texts *projectedTexts, made []byte) []string {
	read, err := c.readProjected(ctx, p, made)
	var lost []*projectedText
	for _, t := range texts.all {
		if t.kept && (err != nil || read[t.match].twice || !sameProjected(read[t.match].runs, t.runs)) {
			lost = append(lost, t)
		}
	}
	return p.names(lost)
}

// sameProjected reports whether two texts are written the same, their inline
// codes included. A format may read as a code what another reads as text.
func sameProjected(a, b []model.Run) bool {
	return model.RenderRunsWithData(a) == model.RenderRunsWithData(b)
}

// namedText is what a file holds under one name. twice says that the name
// stands there more than once, so it does not say which text is meant.
type namedText struct {
	runs  []model.Run
	twice bool
}

// readProjected reads data, a file of the format p is written in, and returns
// what it holds for each named text, by match key: the translation in a file
// that holds both languages, and the text itself in any other.
func (c *Connector) readProjected(ctx context.Context, p projection, data []byte) (map[string]namedText, error) {
	name := string(c.formatReg.WriterFormatFor(registry.FormatID(p.format), p.source, p.out))
	reader, err := c.formatReg.NewReader(registry.FormatID(name))
	if err != nil {
		return nil, fmt.Errorf("create reader for %s: %w", name, err)
	}
	defer reader.Close()
	if err := c.configureReaderFor(reader, name, p.source); err != nil {
		return nil, fmt.Errorf("apply the format config in kapi.yaml for %s: %w", name, err)
	}
	body := bytes.NewReader(data)
	doc := &model.RawDocument{URI: p.out, FormatID: name, Reader: io.NopCloser(body), ReaderAt: body, Size: body.Size(), TargetLocale: model.LocaleID(p.locale)}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, err
	}
	out := map[string]namedText{}
	var readErr error
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			readErr = errors.Join(readErr, pr.Error)
			continue
		}
		b, ok := pr.Part.Resource.(*model.Block)
		if !ok || pr.Part.Type != model.PartBlock || b.Name == "" {
			continue
		}
		runs := b.SourceRuns()
		if e, ok := b.TargetEdition(model.LocaleID(p.locale)); ok && hasText(e.Runs) {
			runs = e.Runs
		}
		match := localMatchKey(b)
		_, twice := out[match]
		out[match] = namedText{runs: runs, twice: twice}
	}
	return out, readErr
}

// renderProjection reads the source of p, gives each block the runs give
// returns for it, and writes the file to w with the writer the output path's
// format names. A block give returns nothing for keeps its source.
func (c *Connector) renderProjection(ctx context.Context, p projection, give func(*model.Block) []model.Run, w io.Writer) error {
	// Read source.
	reader, err := c.formatReg.NewReader(registry.FormatID(p.format))
	if err != nil {
		return fmt.Errorf("create reader for %s: %w", p.format, err)
	}
	defer reader.Close()

	// The writer is chosen from the OUTPUT path, not the source format. A
	// recipe target whose extension differs from its source is a cross-format
	// projection. Writing source-format bytes to that path would corrupt the
	// target (a JSON document under a .mo name, say).
	// registry.WriterFormatFor is the same rule the host flow runner applies.
	writerFormat := c.formatReg.WriterFormatFor(registry.FormatID(p.format), p.source, p.out)
	writer, err := c.formatReg.NewWriter(writerFormat)
	if err != nil {
		return fmt.Errorf("create writer for %s: %w", writerFormat, err)
	}

	// The recipe's configuration, on both halves. The read here re-derives the
	// blocks a pulled translation is matched against, so a reader configured any
	// other way offers the pull leaves the recipe never declared translatable
	// and the write puts a translation on the document's structure.
	if err := c.configureReaderFor(reader, p.format, p.source); err != nil {
		return fmt.Errorf("apply the format config in kapi.yaml for %s: %w", p.format, err)
	}
	if err := c.configureWriterFor(writer, string(writerFormat), p.source); err != nil {
		return fmt.Errorf("apply the writer config in kapi.yaml for %s: %w", writerFormat, err)
	}

	// A skeleton store lets a SAME-format writer reconstruct non-translatable
	// content (frontmatter, structural markup, etc.) byte-exactly from the
	// source. NewWiredSkeleton wires it only for an eligible same-format pair.
	// A cross-format writer reconstructs from the content model instead, and
	// must never be fed a foreign skeleton.
	skelStore, err := format.NewWiredSkeleton(reader, writer)
	if err != nil {
		return fmt.Errorf("create skeleton store: %w", err)
	}
	if skelStore != nil {
		defer skelStore.Close()
	}

	f, err := rootpath.OpenRegular(c.project.Root, p.source)
	if err != nil {
		return fmt.Errorf("open source file %s: %w", p.source, err)
	}

	doc := &model.RawDocument{
		URI:      p.source,
		FormatID: p.format,
		Reader:   f,
		ReaderAt: f,
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		f.Close()
		return fmt.Errorf("open document %s: %w", p.source, err)
	}

	// Collect parts, injecting targets. A source that does not read to its
	// end would leave the file without the texts after the error.
	var parts []*model.Part
	var readErr error
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			readErr = errors.Join(readErr, pr.Error)
			continue
		}
		if b, ok := pr.Part.Resource.(*model.Block); ok && pr.Part.Type == model.PartBlock {
			if runs := give(b); runs != nil {
				b.SetTargetRuns(model.LocaleID(p.locale), runs)
			}
		}
		parts = append(parts, pr.Part)
	}
	if readErr != nil {
		return fmt.Errorf("read source file %s: %w", p.source, readErr)
	}

	// For formats that need the original file content for reconstruction
	// (openxml, idml, odf, epub: ZIP-based formats that rebuild from original).
	if sps, ok := writer.(format.SourcePathSetter); ok {
		sps.SetSourcePath(p.source)
	} else if ocs, ok := writer.(format.OriginalContentSetter); ok {
		srcBytes, err := readInRoot(c.project.Root, p.source)
		if err != nil {
			return fmt.Errorf("read source for writer: %w", err)
		}
		ocs.SetOriginalContent(srcBytes)
	}

	// Apply locale-variant media replacements (Bowrain AD-007).
	if mrs, ok := writer.(MediaReplacementSetter); ok {
		for _, mr := range p.media {
			mrs.SetMediaReplacement(mr.ZipPath, mr.Media)
		}
	}

	format.WriteInLanguage(writer, model.LocaleID(p.locale), p.spelled)

	if err := writer.SetOutputWriter(w); err != nil {
		return fmt.Errorf("set output: %w", err)
	}
	outCh := make(chan *model.Part, len(parts))
	for _, part := range parts {
		outCh <- part
	}
	close(outCh)
	if err := writer.Write(ctx, outCh); err != nil {
		return fmt.Errorf("write translated file: %w", err)
	}
	return writer.Close()
}

// projectedBlocks are the blocks a projection of itemName into locale is
// written from: the ones this pull was sent, after the ones the last known
// translations hold for the texts it was sent no translation for. A text whose
// source changed since takes none of the earlier ones.
func projectedBlocks(known *lastKnownFile, itemName, locale string, sent []apiclient.SyncBlock) []apiclient.SyncBlock {
	if known == nil {
		return sent
	}
	byMatch := make(map[string]apiclient.SyncBlock, len(sent))
	for _, sb := range sent {
		byMatch[syncMatchKey(sb)] = sb
	}
	var out []apiclient.SyncBlock
	for _, sb := range known.Blocks {
		if sb.ItemName != itemName || len(sb.Targets[locale]) == 0 {
			continue
		}
		now, ok := byMatch[syncMatchKey(sb)]
		if ok && (len(now.Targets[locale]) > 0 ||
			runsKey(apiclient.SyncBlockToBlock(now).SourceRuns()) != runsKey(apiclient.SyncBlockToBlock(sb).SourceRuns())) {
			continue
		}
		out = append(out, sb)
	}
	return append(slices.Clone(sent), out...)
}

// pulledProjection returns a projection into one of locales an earlier pull
// of this stream wrote, or "" when there is none.
func (c *Connector) pulledProjection(locales []string) string {
	for _, f := range c.cache.Pulled[heldStream(c.stream)] {
		if slices.Contains(locales, f.Language) && !c.pullsAnEdition(f.Item, f.File) {
			return f.File
		}
	}
	return ""
}
