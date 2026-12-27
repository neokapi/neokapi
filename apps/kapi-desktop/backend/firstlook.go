package backend

// The first look at a project. Opening a project runs the pass that `kapi
// explain` runs the first time (host.App.FirstLook): it reads the files, asks
// no AI model, and files what they already do as suggestions. It runs beside the
// window, which shows the files at once. While it runs, the surfaces that count
// what waits for a person carry Looking, so an empty list is not shown as an
// answer.

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/neokapi/neokapi/core/check"
)

// firstLook is a tab's first look: the one that runs, or none.
type firstLook struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	// done is closed when the look that runs has ended and its event is sent,
	// nil when none runs.
	done chan struct{}
}

// startFirstLook starts the first look at a tab's project when it is still to
// come, and returns without waiting for it. `workspace:changed` tells the
// frontend that it ended.
func (a *App) startFirstLook(op *openProject) {
	if op == nil || op.contextOnly || op.Project == nil || op.Path == "" {
		return
	}
	// A folder opened without a recipe is read only when its drafted recipe
	// names files, as SyncProjectStore reads it.
	if broadFolder(filepath.Dir(op.Path)) || (op.unsaved.Load() && len(op.Project.Collections) == 0) {
		return
	}
	op.look.mu.Lock()
	defer op.look.mu.Unlock()
	if op.look.done != nil || !a.hostEngine().FirstLookDue(context.Background(), op.Path) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	op.look.cancel, op.look.done = cancel, done
	// The look reads through an engine of its own, since an engine's document
	// cache serves one operation at a time.
	engine, recipe := a.newProjectEngine(op), op.Path
	go func() {
		if err := engine.FirstLook(ctx, recipe); err != nil && !errors.Is(err, context.Canceled) {
			a.logger.Printf("first look at %s: %v", recipe, err)
		}
		cancel()
		op.look.mu.Lock()
		op.look.done = nil
		op.look.mu.Unlock()
		a.emitEvent("workspace:changed", nil)
		close(done)
	}()
}

// stopFirstLook cancels the look that runs and waits until it has ended, so
// the stores it reads can close. It reports whether one ran.
func (op *openProject) stopFirstLook() bool {
	op.look.mu.Lock()
	cancel, done := op.look.cancel, op.look.done
	op.look.mu.Unlock()
	if done == nil {
		return false
	}
	cancel()
	<-done
	return true
}

// awaitFirstLook waits for the look that runs, if one does.
func (op *openProject) awaitFirstLook() {
	op.look.mu.Lock()
	done := op.look.done
	op.look.mu.Unlock()
	if done != nil {
		<-done
	}
}

// looking reports a first look in progress.
func (op *openProject) looking() bool {
	op.look.mu.Lock()
	defer op.look.mu.Unlock()
	return op.look.done != nil
}

// notePersonCheck notes a run a person asked for over every file, which the
// first steps read (host.ProjectStepsTaken). A note that cannot be written
// leaves the run as it is.
func (a *App) notePersonCheck(op *openProject, res *CheckRunResult) {
	if err := a.hostEngine().NoteProjectChecked(context.Background(), op.Path, check.Verdict(res.Verdict)); err != nil {
		a.logger.Printf("note the check of %s: %v", op.Path, err)
	}
}
