package vtt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/internal/cuetext"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for WebVTT subtitle files.
type Writer struct {
	format.BaseFormatWriter
	skeletonStore *format.SkeletonStore
	wroteHeader   bool
	firstCue      bool
}

// Ensure Writer implements SkeletonStoreConsumer.
var _ format.SkeletonStoreConsumer = (*Writer)(nil)

// NewWriter creates a new VTT writer.
func NewWriter() *Writer {
	return &Writer{
		FormatName: "vtt",
		firstCue:   true,
	}
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts from a channel and writes reconstructed VTT.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	if w.skeletonStore != nil {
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
		return fmt.Errorf("vtt writer: flush skeleton: %w", err)
	}
	return w.writeFromSkeleton(blocksByID)
}

// writeFromSkeleton reads skeleton entries and fills in block content.
func (w *Writer) writeFromSkeleton(blocks map[string]*model.Block) error {
	return format.BufferedSkeletonWrite(w.skeletonStore, blocks, w.Output, w.renderRef, nil)
}

// renderRef returns the bytes a SkeletonRef contributes for the given block.
// A nil block contributes nothing, matching a map miss.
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
	case model.PartData:
		return w.writeData(part)
	default:
		return nil
	}
}

func (w *Writer) writeData(part *model.Part) error {
	data, ok := part.Resource.(*model.Data)
	if !ok {
		return errors.New("vtt writer: expected Data resource")
	}

	if data.Name == "vtt-header" {
		header := data.Properties["content"]
		if header == "" {
			header = "WEBVTT"
		}
		if _, err := fmt.Fprint(w.Output, header); err != nil {
			return err
		}
		w.wroteHeader = true
	}
	// Cue identifiers are handled inline with blocks
	return nil
}

// blockText renders a cue's text from its runs. An inline code writes the
// bytes of the code with its id in the source as read, so a translation keeps
// the source's markup and adds none of its own. Text that renders as the
// source was read is written unchanged; other text has '&', '<' and '>'
// escaped, so it reads back as the same text. The writer refuses a cue that
// holds a code the source does not, or text that would end the cue: the
// string "-->", which WebVTT cue text may not hold, or a blank line followed
// by more text.
func (w *Writer) blockText(block *model.Block) (string, error) {
	runs, locale := block.SourceRuns(), model.LocaleID("")
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		runs, locale = block.TargetRuns(w.Locale), w.Locale
	}
	asRead, _ := block.SourceAsRead()
	text, unchanged, err := cuetext.Render(runs, asRead, cuetext.WebVTT)
	if err != nil {
		return "", format.RefuseBlock("vtt", locale, block, err)
	}
	if unchanged {
		return text, nil
	}
	plain, err := cuetext.Unescaped(runs, asRead)
	if err != nil {
		return "", format.RefuseBlock("vtt", locale, block, err)
	}
	if err := checkCueText(plain); err != nil {
		return "", format.RefuseBlock("vtt", locale, block, err)
	}
	return text, nil
}

// checkCueText reports text that a reader would not read back as one cue.
func checkCueText(text string) error {
	if strings.Contains(text, "-->") {
		return errors.New(`cue text may not contain "-->"`)
	}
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
	}
	return nil
}

func (w *Writer) writeBlock(part *model.Part) error {
	block, ok := part.Resource.(*model.Block)
	if !ok {
		return errors.New("vtt writer: expected Block resource")
	}

	text, err := w.blockText(block)
	if err != nil {
		return err
	}

	// Cue timing is the format-agnostic TimingAnnotation (AD-002); format it to
	// VTT syntax. Fall back to a legacy timecode property if no anchor is set.
	timecode := block.Properties["timecode"]
	if t, ok := block.Timing(); ok && t != nil {
		timecode = formatVTTTimecode(t.StartMS, t.EndMS)
		if settings := block.Properties["cue-settings"]; settings != "" {
			timecode += " " + settings
		}
	}
	cueID := block.Properties["cue-id"]

	// A valid WebVTT file must start with the WEBVTT signature. When writing from
	// a non-VTT source (e.g. audio → ASR → VTT) no header Data part arrives, so
	// emit a default one before the first cue.
	if !w.wroteHeader {
		if _, err := io.WriteString(w.Output, "WEBVTT"); err != nil {
			return err
		}
		w.wroteHeader = true
	}

	// Blank line separator before cue
	if _, err := fmt.Fprint(w.Output, "\n\n"); err != nil {
		return err
	}

	// Write cue identifier if present
	if cueID != "" {
		if _, err := fmt.Fprintf(w.Output, "%s\n", cueID); err != nil {
			return err
		}
	}

	// Write timecode
	if _, err := fmt.Fprintf(w.Output, "%s\n", timecode); err != nil {
		return err
	}

	// Write subtitle text
	if _, err := fmt.Fprint(w.Output, text); err != nil {
		return err
	}

	w.firstCue = false
	return nil
}
