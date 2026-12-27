package host

import (
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/registry"
)

// runSink is where a flow run sends its results. It is resolved once, before
// any file is read, and the run and `--explain` both use the one answer.
type runSink struct {
	flow.Locator
	// declared reports that -o or the flow's own sink: chose the sink. An
	// undeclared store sink falls back to files when the project has no store
	// to open; a declared one stops the run.
	declared bool
}

// writesNothing reports a `none` sink: the steps run and report, and the
// document is discarded.
func (s runSink) writesNothing() bool { return s.Kind() == flow.BindingNone }

// commits reports a `store` sink: the run commits its results to the project,
// and `kapi merge` writes the files.
func (s runSink) commits() bool { return s.Kind() == flow.BindingStore }

// writerFormat is the format an interchange scheme sets for the output
// (`xliff:out.xliff`), or "" when the output's extension decides.
func (s runSink) writerFormat() registry.FormatID { return registry.FormatID(s.Format()) }

// resolveRunSink answers where a flow run over inputPaths sends its results: -o
// when it is given, else the sink: of the flow, else the project's store in a
// project and a file outside one. spec is nil for a flow with no spec of its
// own. The values are the locators of [flow.ParseLocator].
func (a *App) resolveRunSink(cmd Command, spec *flow.StepsSpec, inputPaths []string) (runSink, error) {
	if a.convergeWriteFiles {
		// `kapi up` reads its coverage from the target files, so a pass always
		// writes them.
		return runSink{Scheme: flow.SchemeFile}, nil
	}
	if out, _ := cmd.Flags().GetString("output"); out != "" {
		return a.declaredSink(flow.ParseLocator(out), "`-o "+out+"`")
	}
	if !cmd.Flags().Changed("output") {
		if spec != nil {
			if loc, ok := spec.SinkLocator(); ok {
				at := "`sink: " + spec.Sink + "`"
				if loc.Path != "" {
					// A project a person opens must not choose a path on their
					// disk, so only -o gives one.
					return runSink{}, fmt.Errorf("%s: a flow gives the kind of its output and no path. Give the path with -o", at)
				}
				return a.declaredSink(loc, at)
			}
		}
		if a.ProjectContext != nil || len(inputPaths) == 0 || kpzWorkspaceInput(inputPaths) {
			return runSink{Scheme: flow.SchemeStore}, nil
		}
	}
	return runSink{Scheme: flow.SchemeFile}, nil
}

// declaredSink checks a sink that -o or a flow declares. at is the declaration
// as it is written, for the error.
func (a *App) declaredSink(loc flow.Locator, at string) (runSink, error) {
	switch loc.Kind() {
	case flow.BindingNone:
		if loc.Path != "" {
			return runSink{}, fmt.Errorf("%s: none writes nothing, so it takes no path", at)
		}
	case flow.BindingStore:
		if loc.Path != "" {
			return runSink{}, errKpzCreateWithExtract
		}
		if a.ProjectContext == nil {
			return runSink{}, fmt.Errorf("%s keeps the result in a project, and this run has none. Give the project with -p, or a file with -o", at)
		}
	case flow.BindingInterchange:
		if loc.Path == "" {
			return runSink{}, fmt.Errorf("%s needs a file. Give it with -o, such as `-o %s:out/{name}_{lang}.%s`", at, loc.Scheme, loc.Scheme)
		}
		if !a.canWriteInterchange(loc) {
			return runSink{}, fmt.Errorf("%s: kapi has no writer for this format. Write xliff:, po: or tmx:, or a file of another format", at)
		}
	}
	return runSink{Locator: loc, declared: true}, nil
}

// canWriteInterchange reports whether a writer is registered for an interchange
// locator: for its scheme, or for the extension of a path without one.
func (a *App) canWriteInterchange(loc flow.Locator) bool {
	id := registry.FormatID(loc.Format())
	if id == "" {
		detected, err := a.FormatReg.Detect(loc.Path, registry.DetectOptions{ExtensionOnly: true, Writer: true})
		if err != nil {
			return false
		}
		id = detected
	}
	_, err := a.FormatReg.NewWriter(id)
	return err == nil
}

// errSinkNeedsStore stops a run whose declared sink is the project store when
// that store does not open.
var errSinkNeedsStore = errors.New("the project store does not open, so the run has nowhere to keep its result")
