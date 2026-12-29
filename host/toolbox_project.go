package host

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sync"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
)

// The text commands (kcat, kgrep, kdiff, kconv, kapi inspect --stats) read a
// file of a project with the settings a run reads it with: the format of its
// collection, the format configuration of kapi.yaml, and the project's encoding
// and source language. ksed edits through the change service, whose
// projectChangeLayout applies the same settings.

// textProjectKey is the context key of the project of a text command.
type textProjectKey struct{}

// textProject is the project a text command works in. It is loaded for the first
// file inside it, so a command on other files needs no valid kapi.yaml.
type textProject struct {
	root   string
	layout func() (*projectChangeLayout, error)
}

// ReadInProject returns ctx for a text command that reads each file of cmd's
// project with the project's format settings: the project set with -p or
// KAPI_PROJECT, or the one around the working directory. A file outside it, and
// every file when there is no project, is read with the format detection finds.
func (a *App) ReadInProject(ctx context.Context, cmd Command) (context.Context, error) {
	recipe, err := ResolveProjectPath(cmd)
	if err != nil || recipe == "" {
		return ctx, err
	}
	a.InitRegistries()
	opts := ChangeServiceOptions{Project: recipe, Encoding: a.Encoding, SourceLocale: model.LocaleID(a.SourceLang)}
	return context.WithValue(ctx, textProjectKey{}, &textProject{
		root:   filepath.Dir(recipe),
		layout: sync.OnceValues(func() (*projectChangeLayout, error) { return a.newProjectLayout(opts) }),
	}), nil
}

// textFile is how a text command reads a file: its format, its reader with the
// configuration that applies, and the language and charset it is read in.
type textFile struct {
	format string
	reader format.DataFormatReader
	source model.LocaleID
	// encoding is the charset of the file, and of the file a conversion writes.
	encoding string
	// config is the configuration of the project for a writer of a format, nil
	// outside a project.
	config func(format string) map[string]any
}

// openText returns how the document at path is read, or the member entry of the
// archive at path. The format is the one --format sets, with the preset in it
// over the project's configuration, else the one the project binds, else the one
// detection finds in content. An error after the format is known comes with that
// format.
func (a *App) openText(ctx context.Context, path, entry string, content io.ReadSeeker) (textFile, error) {
	in, err := textProjectOf(ctx, path, entry)
	if err != nil {
		return textFile{}, err
	}
	t := textFile{source: model.LocaleID(a.SourceLocale()), encoding: a.InputEncoding()}
	if in.layout != nil {
		t.source, t.encoding, t.config = in.layout.source, in.layout.enc, in.config
	}
	switch {
	case a.FormatFlag != "":
		t.reader, t.format, err = a.NewConfiguredReader(a.FormatFlag)
	case in.format != "":
		t.reader, t.format, err = a.NewConfiguredReader(in.format)
	default:
		named := path
		if entry != "" {
			named = entry
		}
		if t.format, err = a.resolveFormatFrom(named, content); err != nil {
			return t, err
		}
		if t.reader, err = a.FormatReg.NewReader(registry.FormatID(t.format)); err != nil {
			err = fmt.Errorf("no reader for format %q: %w", t.format, err)
		}
	}
	if err != nil {
		return t, err
	}
	if t.config != nil {
		cfg := t.config(t.format)
		if a.FormatFlag != "" {
			cfg = a.underPreset(cfg, a.FormatFlag)
		}
		if err := applyFormatConfig(t.reader, cfg); err != nil {
			return t, fmt.Errorf("apply the %s configuration: %w", t.format, err)
		}
	}
	return t, nil
}

// boundText is a file of a project, as kapi.yaml binds it.
type boundText struct {
	// layout is the project's, nil for a file outside the project.
	layout *projectChangeLayout
	// format is the format the project reads the file with, "" where detection
	// decides.
	format string
	// config is the project's configuration for a reader or writer of a format.
	config func(format string) map[string]any
}

// textProjectOf returns how the project in ctx binds the file at path, or the
// member entry of an archive at path.
func textProjectOf(ctx context.Context, path, entry string) (boundText, error) {
	p, _ := ctx.Value(textProjectKey{}).(*textProject)
	if p == nil || path == "" || path == StdinName {
		return boundText{}, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return boundText{}, err
	}
	rel, err := filepath.Rel(p.root, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return boundText{}, nil
	}
	l, err := p.layout()
	if err != nil {
		return boundText{}, err
	}
	b := boundText{layout: l, config: func(name string) map[string]any { return l.formatConfig(name, "", nil) }}
	if entry != "" {
		return b, nil
	}
	ref := filepath.ToSlash(rel)
	if rf, ok := l.sourceFile(ref); ok {
		b.bind(l, rf.Format, rf.Item)
		return b, nil
	}
	if mayNameTranslation(l.proj, ref) {
		t, ok, err := l.translationFile(ref)
		if err != nil {
			return boundText{}, err
		}
		if ok {
			rf := l.index.sources[t.source]
			if u, ok := l.editionUnits(rf)[t.locale]; ok {
				b.bind(l, u.TargetFormat, rf.Item)
				return b, nil
			}
		}
	}
	b.format = l.pctx.DetectFormat(l.app.FormatReg, abs)
	return b, nil
}

// bind sets the format of a collection's file and the configuration of item for
// that format.
func (b *boundText) bind(l *projectChangeLayout, name string, item *project.ContentItem) {
	b.format = name
	b.config = func(f string) map[string]any { return l.formatConfig(f, name, item) }
}
