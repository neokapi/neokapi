package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// readsRetired are the store methods that answer about a retired item on
// purpose, and why.
var readsRetired = map[string]string{
	"RetiredAmong": "names the retired items",

	"GetChanges":       "the change log announces the removal",
	"GetLatestChanges": "the change log announces the removal",
	"LatestCursor":     "the change log announces the removal",

	"GetBlockHistory":   "a block's history stays readable by the block's id",
	"EditionHistory":    "a translation's history stays readable by its unit",
	"EditionWriters":    "who wrote a translation is kept with its history",
	"LastTargetAuthors": "who wrote a translation is kept with its history",
	"DirectedTargets":   "whether that writer directed it is kept with the same history",

	"ListUnitDecisions":        "the decision ledger is whole: a checkout compares its record with it",
	"ListUnitDecisionsSince":   "the decision ledger is whole",
	"ListUnitDecisionsBy":      "the decisions a member made, retired files included",
	"ListUnitDecisionsOn":      "the decisions on a unit the caller names",
	"ListUnitDecisionsOnUnits": "the decisions on units the caller names",
	"UnitDecisionsOf":          "the decisions on units the caller names",
	"GetUnitDecision":          "the decision on a unit the caller names",
	"DecisionsComponent":       "folds the whole ledger",
	"DecisionProvenance":       "reads beside the ledger",
	"TallyDecisions":           "counts who decided what, retired files included",
}

// notCalled are the store methods the test below has no arguments for, or that
// answer nothing about content, and why.
var notCalled = map[string]string{
	"BeginBlockWrite": "opens a write, and holds its transaction until the caller ends it",
}

// A read of the store that names main answers as if a retired item were not
// there. The methods are enumerated by reflection and called with every
// argument that could name the item, so a read added later is held to it
// without being listed here. The session is read-only, so a method that writes
// is refused and answers nothing.
func TestEveryStoreReadLeavesARetiredItemOut(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()

	keep := []*model.Block{blockWithTarget("k1", "Keep these words", "Behold disse ordene", model.TargetStatusTranslated)}
	storeFile(t, s, p.ID, "app/keep.json", keep)

	names := &readNames{project: p.ID, item: "app/gone.json", itemID: "absent-item", block: "absent-block", unit: "g1", collection: "absent-collection"}
	classify(t, s, p.ID)
	reads := readOnlyStore(t, s)
	before := callReads(t, reads, names)

	gone := []*model.Block{
		blockWithTarget("g1", "Retire these words", "Trekk tilbake disse ordene", model.TargetStatusTranslated),
		blockWithTarget("g2", "Words that wait for review", "Ord som venter", model.TargetStatusTranslated),
		blockWithText("g3", "Words nobody translated"),
	}
	storeFile(t, s, p.ID, "app/gone.json", gone)
	require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		row := rowOf(t, s, p.ID, "main", "app/gone.json", "g2")
		_, err := tx.RecordEditionWrites(ctx, p.ID, "main", "author", []venue.EditionWrite{{
			ItemName: "app/gone.json", Unit: "g2", Variant: "nb", Writer: venue.WriterPerson,
			Revision: model.EditionRevision(row.Block, model.EditionKey{Locale: "nb"}), Basis: sourceRevision("Words that wait for review"),
		}})
		return err
	}))
	approveNB(t, s, p.ID, "app/gone.json", "g1", "Retire these words")
	classify(t, s, p.ID)
	item, err := s.GetItem(ctx, p.ID, "main", "app/gone.json")
	require.NoError(t, err)
	names.itemID = item.ID
	names.block = blockIDOf(t, s, p.ID, "app/gone.json", "g2")
	live := callReads(t, reads, names)

	retire(t, s, p.ID, "app/gone.json")
	retired := callReads(t, reads, names)

	var sees []string
	for method, want := range before {
		differs := func(got []string) int {
			for i := range want {
				if want[i] != got[i] {
					return i
				}
			}
			return -1
		}
		if differs(live[method]) >= 0 {
			sees = append(sees, method)
		}
		at := differs(retired[method])
		if why, ok := readsRetired[method]; ok {
			assert.GreaterOrEqual(t, at, 0, "%s is listed in readsRetired (%s) and shows nothing of a retired item", method, why)
			continue
		}
		if at >= 0 {
			t.Errorf("%s shows a retired item. Leave it out, or say why not in readsRetired.\nwithout the file: %.600s\nretired:          %.600s", method, want[at], retired[method][at])
		}
	}
	slices.Sort(sees)
	// The calls reach the content: these answer differently while the file is
	// live, so their silence about the retired one means something.
	for _, method := range []string{
		"GetItem", "GetItemByID", "ListItems", "GetBlock", "GetBlocks", "CountBlocks", "CountItemBlocks", "ItemBlocks",
		"GetBlockStats", "ListBlockHashes", "CountCollectionCoverage", "ListPendingReview", "CountReviewDeck",
		"ListReviewDeck", "ShipGateRollup", "TallyDecisionBasis", "TouchedBlocksByID",
	} {
		assert.Contains(t, sees, method, "%s does not show the file while it is live, so the test proves nothing about it", method)
	}
}

// readNames are the values a read can name the item by.
type readNames struct{ project, item, itemID, block, unit, collection string }

// callReads calls every method of the store that takes a context with each
// combination of arguments a caller could use, and returns its answers in
// order. A refused call answers with nothing.
func callReads(t *testing.T, s *PostgresStore, n *readNames) map[string][]string {
	t.Helper()

	ctxType, errType := reflect.TypeFor[context.Context](), reflect.TypeFor[error]()
	out := map[string][]string{}
	store := reflect.ValueOf(s)
	for m := range store.Type().Methods() {
		if _, skip := notCalled[m.Name]; skip || m.Type.NumIn() < 2 || m.Type.In(1) != ctxType {
			continue
		}
		answers := m.Type.NumOut() > 1 || (m.Type.NumOut() == 1 && m.Type.Out(0) != errType)
		if !answers {
			continue
		}
		choices := make([][]reflect.Value, 0, m.Type.NumIn()-2)
		for i := 2; i < m.Type.NumIn(); i++ {
			vs := n.arguments(m.Type.In(i), i-2)
			if len(vs) == 0 {
				t.Fatalf("%s takes a %s this test cannot make: teach readNames.arguments to, or list it in notCalled with the reason", m.Name, m.Type.In(i))
			}
			choices = append(choices, vs)
		}
		for _, args := range combinations(choices) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			res := store.MethodByName(m.Name).Call(append([]reflect.Value{reflect.ValueOf(ctx)}, args...))
			timedOut := ctx.Err() != nil
			cancel()
			if timedOut {
				t.Fatalf("%s did not answer: list it in notCalled with the reason", m.Name)
			}
			if last := res[len(res)-1]; last.Type() == errType && !last.IsNil() {
				out[m.Name] = append(out[m.Name], "")
				continue
			}
			var answer []any
			for _, r := range res {
				answer = append(answer, r.Interface())
			}
			data, err := json.Marshal(answer)
			if err != nil { // a map keyed by a struct, which fmt prints in order
				data = fmt.Appendf(nil, "%+v", answer)
			}
			out[m.Name] = append(out[m.Name], n.canonical(string(data)))
		}
	}
	return out
}

// canonical spells an answer without the ids the store minted, which an
// answer echoes when it is asked about them.
func (n *readNames) canonical(answer string) string {
	answer = strings.NewReplacer(n.itemID, "absent-item", n.block, "absent-block").Replace(answer)
	var v any
	if json.Unmarshal([]byte(answer), &v) != nil {
		return answer
	}
	data, err := json.Marshal(v) // object keys in order
	if err != nil {
		return answer
	}
	return string(data)
}

// arguments are the values to try for one parameter. position counts the
// parameters after the context: the first string is the project, and the
// second is the stream unless the method names something else there.
func (n *readNames) arguments(typ reflect.Type, position int) []reflect.Value {
	all := []string{n.item, n.itemID, n.block, n.unit, n.collection, "nb", "reviewer"}
	var values []any
	switch typ {
	case reflect.TypeFor[string]():
		switch position {
		case 0:
			values = []any{n.project}
		case 1:
			values = []any{"main", n.item, n.itemID, n.block, "nb"}
		default:
			for _, s := range append([]string{""}, all...) {
				values = append(values, s)
			}
		}
	case reflect.TypeFor[[]string]():
		values = []any{all}
	case reflect.TypeFor[[][]string]():
		values = []any{[][]string{all}}
	case reflect.TypeFor[int]():
		values = []any{0, 100}
	case reflect.TypeFor[int64]():
		values = []any{int64(0)}
	case reflect.TypeFor[bool]():
		values = []any{true}
	case reflect.TypeFor[time.Time]():
		values = []any{time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)}
	case reflect.TypeFor[time.Duration]():
		values = []any{time.Hour}
	case reflect.TypeFor[platstore.BlockQuery]():
		q := platstore.BlockQuery{ProjectID: n.project, Stream: "main", Limit: 100}
		byItem, byID := q, q
		byItem.ItemName = n.item
		byID.IDs = []string{n.block}
		values = []any{q, byItem, byID}
	case reflect.TypeFor[platstore.ReviewDeckQuery]():
		values = []any{platstore.ReviewDeckQuery{ProjectID: n.project, Stream: "main", Locale: "nb"}}
	case reflect.TypeFor[[]platstore.ItemUnit]():
		values = []any{[]platstore.ItemUnit{{ItemName: n.item, Unit: n.unit}}}
	case reflect.TypeFor[[]platstore.TouchedBlockRef]():
		values = []any{[]platstore.TouchedBlockRef{{ItemName: n.item, Unit: n.unit}}}
	case reflect.TypeFor[[]platstore.WorkedTextRef]():
		values = []any{[]platstore.WorkedTextRef{{ProjectID: n.project, Stream: "main", BlockID: n.block, Locale: "nb"}}}
	default:
		v := reflect.New(typ).Elem()
		if typ.Kind() == reflect.Struct {
			for field, value := range v.Fields() {
				fill := map[string]string{"ProjectID": n.project, "Stream": "main", "Locale": "nb", "Variant": "nb"}
				if s, ok := fill[field.Name]; ok && value.Kind() == reflect.String {
					value.SetString(s)
				}
				if field.Name == "Locales" {
					value.Set(reflect.ValueOf([]string{"nb"}))
				}
			}
			return []reflect.Value{v}
		}
		// A method that takes a slice, a pointer or a function of its own kind
		// writes what it is given, and the read-only session refuses it.
		switch typ.Kind() {
		case reflect.Slice, reflect.Pointer, reflect.Map, reflect.String:
			return []reflect.Value{v}
		case reflect.Func:
			return []reflect.Value{reflect.MakeFunc(typ, func([]reflect.Value) []reflect.Value {
				out := make([]reflect.Value, typ.NumOut())
				for i := range out {
					out[i] = reflect.Zero(typ.Out(i))
				}
				return out
			})}
		}
		return nil
	}
	out := make([]reflect.Value, len(values))
	for i, v := range values {
		out[i] = reflect.ValueOf(v)
	}
	return out
}

// combinations is the cartesian product of choices, in a stable order.
func combinations(choices [][]reflect.Value) [][]reflect.Value {
	out := [][]reflect.Value{nil}
	for _, c := range choices {
		var next [][]reflect.Value
		for _, prefix := range out {
			for _, v := range c {
				next = append(next, append(slices.Clone(prefix), v))
			}
		}
		out = next
	}
	return out
}

// readOnlyStore is a store over the test's database whose every session is
// read-only.
func readOnlyStore(t *testing.T, s *PostgresStore) *PostgresStore {
	t.Helper()
	config := s.db.Pool().Config()
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	require.NoError(t, err)
	db := storage.WrapPgDB(stdlib.OpenDBFromPool(pool), "", pool)
	t.Cleanup(func() { db.Close() })
	var on string
	require.NoError(t, db.QueryRowContext(t.Context(), `SHOW default_transaction_read_only`).Scan(&on))
	require.Equal(t, "on", on)
	return &PostgresStore{db: db}
}

// storeFile writes one file of main as a push does: what its blocks bring back
// is returned first.
func storeFile(t *testing.T, s *PostgresStore, projectID, name string, blocks []*model.Block) {
	t.Helper()
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		if err := tx.StoreItem(t.Context(), projectID, "main", &platstore.Item{Name: name, Format: "json"}); err != nil {
			return err
		}
		if _, err := tx.ReturnItem(t.Context(), projectID, name, blocks); err != nil {
			return err
		}
		if err := tx.StoreBlocksForItem(t.Context(), projectID, "main", name, blocks); err != nil {
			return err
		}
		_, err := tx.RecordDirector(t.Context(), projectID, "main", "author")
		return err
	}))
}

// classify records the review deck facts of every translation that waits.
func classify(t *testing.T, s *PostgresStore, projectID string) {
	t.Helper()
	waiting, err := s.UnclassifiedReview(t.Context(), platstore.ReviewDeckQuery{ProjectID: projectID, Stream: "main", Locale: "nb"}, 10)
	require.NoError(t, err)
	var facts []platstore.ReviewDeckFacts
	for _, e := range waiting {
		facts = append(facts, platstore.ReviewDeckFacts{BlockID: e.BlockID, Locale: "nb", Basis: e.Basis, Group: "clear"})
	}
	require.NoError(t, s.RecordReviewDeckFacts(t.Context(), projectID, "main", facts))
}

// approveNB records an approval of the Norwegian translation of a unit.
func approveNB(t *testing.T, s *PostgresStore, projectID, itemName, unit, source string) {
	t.Helper()
	row := rowOf(t, s, projectID, "main", itemName, unit)
	require.NotNil(t, row)
	_, err := s.UpsertUnitDecisions(t.Context(), projectID, "main", approvalOf(itemName, unit, source, row))
	require.NoError(t, err)
}

// approvalOf is the approval of the Norwegian translation a row holds.
func approvalOf(itemName, unit, source string, row *venue.StoredBlock) []venue.UnitDecision {
	return []venue.UnitDecision{{
		ItemName: itemName, Unit: unit, Variant: "nb", Status: string(model.TargetStatusEstablished), ReviewState: "approved",
		Revision: model.EditionRevision(row.Block, model.EditionKey{Locale: "nb"}), Basis: sourceRevision(source),
		DecidedBy: "reviewer", DecidedAt: "2026-12-01T10:00:00Z", Updated: "2026-12-01T10:00:00Z",
	}}
}

// retire retires files of main as a push does.
func retire(t *testing.T, s *PostgresStore, projectID string, names ...string) {
	t.Helper()
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		n, err := tx.RetireItems(t.Context(), projectID, names)
		assert.Equal(t, len(names), n, "retired %s", strings.Join(names, ", "))
		return err
	}))
}

// rowOf is the block a stream holds for a unit of a file, or nil.
func rowOf(t *testing.T, s *PostgresStore, projectID, stream, itemName, unit string) *venue.StoredBlock {
	t.Helper()
	rows, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: itemName, Limit: 1000})
	require.NoError(t, err)
	for _, r := range rows {
		if r.SourceID == unit {
			return r
		}
	}
	return nil
}

func blockIDOf(t *testing.T, s *PostgresStore, projectID, itemName, unit string) string {
	t.Helper()
	row := rowOf(t, s, projectID, "main", itemName, unit)
	require.NotNil(t, row, "%s holds no %s", itemName, unit)
	return row.ID
}
