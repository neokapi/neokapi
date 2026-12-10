package backend

import (
	"context"
	"maps"
	"os"
	"time"

	"github.com/neokapi/neokapi/core/project"
)

// fileWatcher belongs to the tab displaying dir.
type fileWatcher struct {
	dir  string
	stop context.CancelFunc
}

func watchProjectFiles(app *App, tabID, dir string) *fileWatcher {
	ctx, stop := context.WithCancel(app.watchCtx)
	snapshot := fileTimes(ctx, dir)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				current := fileTimes(ctx, dir)
				if ctx.Err() != nil {
					return
				}
				if !maps.EqualFunc(snapshot, current, time.Time.Equal) {
					snapshot = current
					app.emitEvent("project-files-changed", tabID)
				}
			}
		}
	}()
	return &fileWatcher{dir: dir, stop: stop}
}

func fileTimes(ctx context.Context, dir string) map[string]time.Time {
	times := make(map[string]time.Time)
	_ = project.WalkProjectDir(dir, func(rel string, info os.FileInfo) error {
		times[rel] = info.ModTime()
		return ctx.Err()
	})
	return times
}
