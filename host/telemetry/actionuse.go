package telemetry

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// Actions lists what a person can do in Kapi Desktop, under the names that
// app_action_used sends. A test of the app compares actions.json with the
// methods that the window calls (apps/kapi-desktop/backend/actions_test.go).
var Actions = sync.OnceValue(func() []string {
	var actions []string
	if err := json.Unmarshal(actionsJSON, &actions); err != nil {
		panic("telemetry: actions.json: " + err.Error()) // embedded, and read by a test
	}
	return actions
})

//go:embed actions.json
var actionsJSON []byte

// ActionUse counts how often a person uses each action of Actions, until Take.
// The zero value is ready to use. It keeps the counts in memory and writes
// nothing.
type ActionUse struct {
	mu    sync.Mutex
	calls map[string]int
	since time.Time
}

// Used counts one use of an action. A name that is not in Actions is dropped.
func (u *ActionUse) Used(action string) {
	if !slices.Contains(Actions(), action) {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.calls == nil {
		u.calls, u.since = map[string]int{}, time.Now()
	}
	u.calls[action]++
}

// Age returns the time since the first use after the last Take, and zero when
// there is none.
func (u *ActionUse) Age() time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.calls == nil {
		return 0
	}
	return time.Since(u.since)
}

// Take returns the uses of each action since the last call, and starts again.
func (u *ActionUse) Take() map[string]int {
	u.mu.Lock()
	defer u.mu.Unlock()
	calls := u.calls
	u.calls = nil
	return calls
}
