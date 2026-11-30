package srt

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/internal/cuetext"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for SRT subtitle files.
type Writer struct {
	format.BaseFormatWriter
	skeletonStore *format.SkeletonStore
	firstEntry    bool
	// sequence numbers the entries in the generated file.
	sequence int
}

// Ensure Writer implements SkeletonStoreConsumer and StreamingWriter.
var (
	_ format.SkeletonStoreConsumer = (*Writer)(nil)
	_ format.StreamingWriter       = (*Writer)(nil)
)

// StreamingWriter marks this writer as able to consume a streaming skeleton
// interleaved with the Part stream (Write → StreamSkeletonWrite). See [AD-005].
func (w *Writer) StreamingWriter() {}

// NewWriter creates a new SRT writer.
func NewWriter() *Writer {
	return &Writer{
		FormatName: "srt",
		firstEntry: true,
	}
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts from a channel and writes reconstructed SRT.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	if w.skeletonStore != nil {
		if w.skeletonStore.IsStreaming() {
			return format.StreamSkeletonWrite(ctx, w.skeletonStore, parts, w.Output, w.renderRef, nil)
		}
		return w.writeWithSkeleton(ctx, parts)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				return nil
			}
			if err := w.writePart(part); err != nil {
				return err
			}
		}
	}
}

// writeWithSkeleton collects all blocks, then reconstructs output from skeleton entries.
func (w *Writer) writeWithSkeleton(ctx context.Context, parts <-chan *model.Part) error {
	blocksByID := make(map[string]*model.Block)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			if part.Type == model.PartBlock {
				if block, ok := part.Resource.(*model.Block); ok {
					blocksByID[block.ID] = block
				}
			}
		}
	}
done:
	if err := w.skeletonStore.Flush(); err != nil {
		return fmt.Errorf("srt writer: flush skeleton: %w", err)
	}
	return w.writeFromSkeleton(blocksByID)
}

// writeFromSkeleton reads skeleton entries and fills in block content.
func (w *Writer) writeFromSkeleton(blocks map[string]*model.Block) error {
	return format.BufferedSkeletonWrite(w.skeletonStore, blocks, w.Output, w.renderRef, nil)
}

// renderRef returns the bytes a SkeletonRef contributes for the given block,
// shared by the buffered and streaming skeleton paths so both produce identical
// output. A nil block contributes nothing, matching the buffered path's map miss.
func (w *Writer) renderRef(block *model.Block) ([]byte, error) {
	if block == nil {
		return nil, nil
	}
	text, err := w.blockText(block)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

func (w *Writer) writePart(part *model.Part) error {
	switch part.Type {
	case model.PartBlock:
		return w.writeBlock(part)
	default:
		return nil
	}
}

func (w *Writer) writeBlock(part *model.Part) error {
	block, ok := part.Resource.(*model.Block)
	if !ok {
		return errors.New("srt writer: expected Block resource")
	}

	text, err := w.blockText(block)
	if err != nil {
		return err
	}

	// Assign the sequence number at output. An inserted cue shifts the
	// numbers after it without changing the identity of those blocks.
	w.sequence++
	timecode := block.Properties["timecode"]
	if timing, ok := block.Timing(); ok {
		start, end, parsed := parseSRTTimecode(timecode)
		if !parsed || start != timing.StartMS || end != timing.EndMS {
			timecode = formatSRTTime(timing.StartMS) + " --> " + formatSRTTime(timing.EndMS)
		}
	}

	// Blank line separator between entries
	if !w.firstEntry {
		if _, err := fmt.Fprint(w.Output, "\n"); err != nil {
			return err
		}
	}
	w.firstEntry = false

	// Write sequence number
	if _, err := fmt.Fprintf(w.Output, "%d\n", w.sequence); err != nil {
		return err
	}

	// Write timecode
	if _, err := fmt.Fprintf(w.Output, "%s\n", timecode); err != nil {
		return err
	}

	// Write subtitle text
	if _, err := fmt.Fprintf(w.Output, "%s\n", text); err != nil {
		return err
	}

	return nil
}

// blockText renders a cue's text from its runs. An inline code writes the
// bytes of the code with its id in the source as read, so a translation keeps
// the source's markup and adds none of its own. SRT has no escape, so the
// writer refuses text that would read back as markup, such as a typed "<b>".
// It also refuses a cue that holds a code the source does not, or text that
// would end the cue and start another: a blank line followed by more text, or
// a timecode line.
func (w *Writer) blockText(block *model.Block) (string, error) {
	runs, locale := block.SourceRuns(), model.LocaleID("")
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		runs, locale = block.TargetRuns(w.Locale), w.Locale
	}
	asRead, _ := block.SourceAsRead()
	text, unchanged, err := cuetext.Render(runs, asRead, cuetext.SRT)
	if err != nil {
		return "", format.RefuseBlock("srt", locale, block, err)
	}
	if unchanged {
		return text, nil
	}
	if err := checkCueText(text); err != nil {
		return "", format.RefuseBlock("srt", locale, block, err)
	}
	return text, nil
}

// checkCueText reports text that a reader would not read back as one cue.
// A cue ends at a blank line, so a blank line with text after it would start
// a new entry. A timecode line inside a cue is refused too, since a lenient
// player reads it as the start of a cue.
func checkCueText(text string) error {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	blank := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blank = true
			continue
		}
		if blank {
			return errors.New("a blank line inside a cue would end it")
		}
		if _, _, ok := parseSRTTimecode(line); ok {
			return fmt.Errorf("the line %q is a timecode, which would start a new cue", line)
		}
	}
	return nil
}
