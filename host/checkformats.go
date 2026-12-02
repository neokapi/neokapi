package host

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/ignore"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
)

// pendingFormats is what a binding made for named files resolves each file
// with, one at a time (project.FileResolver), and the whole
// content with once a file needs the walk to answer.
type pendingFormats struct {
	mu       sync.Mutex
	reg      *registry.FormatRegistry
	proj     *project.KapiProject
	pctx     *project.ProjectContext
	files    *project.FileResolver
	asked    map[string]bool
	complete bool
}

// runPaths places the files one run asks about: it reads the working
// directory, and each project root's ignore rules, once for the run rather
// than once per file. It belongs to a value that lives for one run (a check's
// format binding or its voice and terms resolvers), so a long-lived host that
// changes directory between runs places each run's files afresh. The zero
// value is ready to use.
type runPaths struct {
	wdOnce sync.Once
	wd     string
	wdErr  error

	mu      sync.Mutex
	ignored map[string]*ignore.Matcher
	// roots holds each project root resolved once for the run.
	roots map[string]*rootpath.Root
}

// abs makes file absolute against the working directory, as filepath.Abs
// does, leaving it as it is when the working directory cannot be read. A nil
// receiver reads the working directory for this file.
func (p *runPaths) abs(file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	if p == nil {
		if r, err := filepath.Abs(file); err == nil {
			return r
		}
		return file
	}
	p.wdOnce.Do(func() { p.wd, p.wdErr = os.Getwd() })
	if p.wdErr != nil {
		return file
	}
	return filepath.Join(p.wd, file)
}

// readFile is rootpath.ReadFile(root, file). A file named relative to the
// working directory is made absolute through p before it is held to root,
// which rootpath would do itself by reading the working directory again. A
// file outside root is opened as named, as rootpath opens it. A nil receiver
// leaves it all to rootpath.
func (p *runPaths) readFile(root, file string) ([]byte, error) {
	if p == nil || root == "" || filepath.IsAbs(file) {
		return rootpath.ReadFile(root, file)
	}
	abs := p.abs(file)
	if !filepath.IsAbs(abs) || !rootpath.IsBeneath(root, abs) {
		return rootpath.ReadFile(root, file)
	}
	f, err := p.root(root).OpenRegular(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// root is root resolved once for the run (rootpath.NewRoot).
func (p *runPaths) root(root string) *rootpath.Root {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.roots[root]
	if !ok {
		if p.roots == nil {
			p.roots = map[string]*rootpath.Root{}
		}
		r = rootpath.NewRoot(root)
		p.roots[root] = r
	}
	return r
}

// runPaths is the binding's runPaths, nil for no binding.
func (f *checkFormats) runPaths() *runPaths {
	if f == nil {
		return nil
	}
	return &f.paths
}

// ignores is ProjectIgnores, reading the ignore rules of root once. A nil
// receiver reads them for this path.
func (p *runPaths) ignores(root, rel string) bool {
	if p == nil {
		return ProjectIgnores(root, rel)
	}
	if root == "" || rel == "" {
		return false
	}
	p.mu.Lock()
	m, ok := p.ignored[root]
	if !ok {
		if p.ignored == nil {
			p.ignored = map[string]*ignore.Matcher{}
		}
		m = ignore.ForProjectDir(root)
		p.ignored[root] = m
	}
	p.mu.Unlock()
	return m.Match(rel, false)
}

// resolve binds the file at abs, spelled the way the binding's root spells
// it, unless it was asked about before. A file outside the root is bound by
// no item, and one whose answer needs the walk binds the whole content.
func (p *pendingFormats) resolve(f *checkFormats, abs string) {
	if p.complete || p.asked[abs] {
		return
	}
	p.asked[abs] = true
	rel, inside := underRoot(f.root, abs)
	if !inside {
		return
	}
	rf, found, exact := p.files.Resolve(rel)
	if !exact {
		p.resolveAll(f)
		return
	}
	if found {
		f.bind(p.proj, []project.ResolvedFile{rf})
	}
}

// resolveAll binds the project's whole content, as newCheckFormats does: a
// recipe whose content will not resolve binds no file.
func (p *pendingFormats) resolveAll(f *checkFormats) {
	if p.complete {
		return
	}
	p.complete = true
	f.byPath = map[string]resolvedFormat{}
	resolved, err := p.pctx.ResolveContent(p.reg)
	if err != nil {
		return
	}
	f.bind(p.proj, resolved)
}

// resolvedSources is the project's source files one run resolved, for the
// steps of the run that would resolve them again.
type resolvedSources struct {
	root  string
	files []string
}

type resolvedSourcesKey struct{}

// withResolvedSources returns ctx carrying files, the source files of the
// project at root, as projectSourceFiles lists them.
func withResolvedSources(ctx context.Context, root string, files []string) context.Context {
	return context.WithValue(ctx, resolvedSourcesKey{}, &resolvedSources{root: root, files: files})
}

// projectSourceFilesIn is projectSourceFiles, answered from the files ctx
// carries for root when it carries them. The caller owns the slice.
func (a *App) projectSourceFilesIn(ctx context.Context, proj *project.KapiProject, root string) ([]string, error) {
	if rs, ok := ctx.Value(resolvedSourcesKey{}).(*resolvedSources); ok && rs.root == root {
		return slices.Clone(rs.files), nil
	}
	return a.projectSourceFiles(proj, root)
}
