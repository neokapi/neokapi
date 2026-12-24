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
	"slices"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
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
	return leftAsItIs("its texts cannot be read back, and it may hold an earlier translation of " + blockList(blocks) + ", which the pull holds back")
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

// projectedText is what a projection writes for one text of the source.
type projectedText struct {
	// source is the text as this checkout reads it, and runs the translation
	// to write for it, nil where the file gets the source.
	source, runs []model.Run
	// sent says that this pull brought runs, held that the gate held back the
	// translation the server has, and kept that runs is what the file holds.
	sent, held, kept bool
}

// written is what the file gets for the text.
func (t *projectedText) written() []model.Run {
	if t.runs != nil {
		return t.runs
	}
	return t.source
}

// pullProjection writes p and reports whether the file changed. A text whose
// translation this pull did not bring, or holds back, keeps what the file
// holds for it. Where that cannot be told, because the format cannot be read
// or does not name its texts as the source does, the file is written from the
// last known translations. It stays as it is, with a leftAsItIs error, when
// one of those is held back, and when the file itself does not read.
func (c *Connector) pullProjection(ctx context.Context, p projection) (bool, error) {
	texts := map[string]*projectedText{}
	give := func(b *model.Block) []model.Run {
		match := targetMatchKey(b.Name, b.SourceText())
		t, seen := texts[match]
		if !seen {
			t = &projectedText{source: b.SourceRuns()}
			texts[match] = t
			if target, known := p.targets[match]; known {
				// The gate measures each translation against the block read
				// here, and the block keeps its source when the gate holds the
				// translation back.
				runs, hold := p.gate.admit(match, b, target)
				_, sent := p.brought[match]
				t.runs, t.sent, t.held = runs, sent && hold == nil, hold != nil
				if sent && hold != nil {
					p.gate.hold(match, hold)
				}
			}
		}
		return t.runs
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
	var made bytes.Buffer
	if err := c.renderProjection(ctx, p, give, &made); err != nil {
		return false, err
	}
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
				return false, leftAsItIs("what it holds for " + blockList(lost) + " cannot be written again as it is")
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

// keepProjected gives each text this pull has no translation for what file,
// the projection as it stands, holds for it. made is the projection as it
// would be written without them. It reports whether a text changed.
//
// A text is found in the file by its name. The name counts only where made,
// read back, holds under it what was written for the text, which says that
// the format keeps the name and the text both.
func (c *Connector) keepProjected(ctx context.Context, p projection, texts map[string]*projectedText, made, file []byte) (bool, error) {
	open := false
	var held []string
	for match, t := range texts {
		open = open || !t.sent
		if t.held {
			held = append(held, p.name(match))
		}
	}
	if !open {
		return false, nil
	}
	slices.Sort(held)
	fresh, err := c.readProjected(ctx, p, made)
	if err != nil {
		// The format cannot be read, as a compiled catalog cannot.
		if len(held) > 0 {
			return false, mayHold(held)
		}
		return false, nil
	}
	was, err := c.readProjected(ctx, p, file)
	if err != nil {
		return false, leftAsItIs("it cannot be read: " + termtext.Error(err))
	}
	kept := false
	for _, match := range slices.Sorted(maps.Keys(texts)) {
		t := texts[match]
		if t.sent {
			continue
		}
		now, ok := fresh[match]
		if !ok || !sameProjected(now, t.written()) {
			if t.held {
				return false, mayHold(held)
			}
			continue
		}
		holds, ok := was[match]
		if !ok || !hasText(holds) || sameProjected(holds, t.source) || sameProjected(holds, t.written()) {
			continue
		}
		t.runs, t.kept, kept = holds, true, true
	}
	return kept, nil
}

// lostProjected names the texts made, read back, holds something else for than
// what was kept of the file. The writer could not write those as they were.
func (c *Connector) lostProjected(ctx context.Context, p projection, texts map[string]*projectedText, made []byte) []string {
	read, err := c.readProjected(ctx, p, made)
	var lost []string
	for match, t := range texts {
		if t.kept && (err != nil || !sameProjected(read[match], t.runs)) {
			lost = append(lost, p.name(match))
		}
	}
	slices.Sort(lost)
	return lost
}

// sameProjected reports whether two texts are written the same, their inline
// codes included. A format may read as a code what another reads as text.
func sameProjected(a, b []model.Run) bool {
	return model.RenderRunsWithData(a) == model.RenderRunsWithData(b)
}

// readProjected reads data, a file of the format p is written in, and returns
// what it holds for each named text, by match key: the translation in a file
// that holds both languages, and the text itself in any other.
func (c *Connector) readProjected(ctx context.Context, p projection, data []byte) (map[string][]model.Run, error) {
	name := string(c.formatReg.WriterFormatFor(registry.FormatID(p.format), p.out))
	reader, err := c.formatReg.NewReader(registry.FormatID(name))
	if err != nil {
		return nil, fmt.Errorf("create reader for %s: %w", name, err)
	}
	defer reader.Close()
	if err := c.configureReaderFor(reader, name, p.source); err != nil {
		return nil, fmt.Errorf("apply the recipe's format config for %s: %w", name, err)
	}
	body := bytes.NewReader(data)
	doc := &model.RawDocument{URI: p.out, FormatID: name, Reader: io.NopCloser(body), ReaderAt: body, Size: body.Size(), TargetLocale: model.LocaleID(p.locale)}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, err
	}
	out := map[string][]model.Run{}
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
		out[targetMatchKey(b.Name, "")] = runs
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
	writerFormat := c.formatReg.WriterFormatFor(registry.FormatID(p.format), p.out)
	writer, err := c.formatReg.NewWriter(writerFormat)
	if err != nil {
		return fmt.Errorf("create writer for %s: %w", writerFormat, err)
	}

	// The recipe's configuration, on both halves. The read here re-derives the
	// blocks a pulled translation is matched against, so a reader configured any
	// other way offers the pull leaves the recipe never declared translatable
	// and the write puts a translation on the document's structure.
	if err := c.configureReaderFor(reader, p.format, p.source); err != nil {
		return fmt.Errorf("apply the recipe's format config for %s: %w", p.format, err)
	}
	if err := c.configureWriterFor(writer, string(writerFormat), p.source); err != nil {
		return fmt.Errorf("apply the recipe's writer config for %s: %w", writerFormat, err)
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

	writer.SetLocale(model.LocaleID(p.locale))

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
		byMatch[targetMatchKey(sb.Name, sb.SourceText)] = sb
	}
	var out []apiclient.SyncBlock
	for _, sb := range known.Blocks {
		if sb.ItemName != itemName || len(sb.Targets[locale]) == 0 {
			continue
		}
		now, ok := byMatch[targetMatchKey(sb.Name, sb.SourceText)]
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
