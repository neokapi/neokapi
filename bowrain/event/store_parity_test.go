package event_test

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// The server holds its PostgreSQL store behind EventEmittingStore, so every
// capability interface of bowrain/core/store that the real store implements
// must be implemented by the decorator too. A capability the decorator lacks
// fails a type assertion on the server's content store while every test on
// the bare store passes: server-started drafts ignored reviewer rejections
// that way. A capability is forwarded explicitly, with the events its writes
// announce.
//
// The one kind of capability a decorator does not forward is one that carries
// a call only admission may make (admission.ReservedCalls, the set
// TestOnlyAdmissionWritesTheContextLog enforces): forwarding it from
// bowrain/event would be a writer of the context log outside admission. Such
// a store interface keeps the reserved calls apart from the reads, so the
// reads are still held to parity here (store.ContextObjectReader).
func TestEventEmittingStore_ImplementsEveryCapabilityOfThePostgresStore(t *testing.T) {
	ifaces := storeInterfaces(t)
	real := reflect.TypeFor[*bstore.PostgresStore]()
	decorator := reflect.TypeFor[*event.EventEmittingStore]()

	names := make([]string, 0, len(ifaces))
	for name := range ifaces {
		names = append(names, name)
	}
	sort.Strings(names)

	reserved := admission.ReservedCalls()
	require.NotEmpty(t, reserved)

	implemented := 0
	for _, name := range names {
		if !hasMethods(real, ifaces[name]) || slices.ContainsFunc(ifaces[name], func(m string) bool {
			return slices.Contains(reserved, m)
		}) {
			continue
		}
		implemented++
		var missing []string
		for _, m := range ifaces[name] {
			want, _ := real.MethodByName(m)
			got, ok := decorator.MethodByName(m)
			if !ok || !sameSignature(want.Type, got.Type) {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("PostgresStore implements store.%s but EventEmittingStore does not (missing or differing: %s); "+
				"forward it in bowrain/event and publish the events its writes announce",
				name, strings.Join(missing, ", "))
		}
	}
	require.Greater(t, implemented, 1, "the scan finds the interfaces the PostgreSQL store implements")
}

func hasMethods(t reflect.Type, methods []string) bool {
	for _, m := range methods {
		if _, ok := t.MethodByName(m); !ok {
			return false
		}
	}
	return true
}

// sameSignature compares two method types taken from reflect.Type.MethodByName,
// whose first parameter is the receiver.
func sameSignature(a, b reflect.Type) bool {
	if a.NumIn() != b.NumIn() || a.NumOut() != b.NumOut() || a.IsVariadic() != b.IsVariadic() {
		return false
	}
	for i := 1; i < a.NumIn(); i++ {
		if a.In(i) != b.In(i) {
			return false
		}
	}
	for i := range a.NumOut() {
		if a.Out(i) != b.Out(i) {
			return false
		}
	}
	return true
}
