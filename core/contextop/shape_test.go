package contextop

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// A push whose operation names a field twice, or whose content is not an
// object, is refused and nothing of it is stored.
func TestAdmit_RefusesAPayloadThatIsNotOneObject(t *testing.T) {
	const (
		ada   = `{"kind":"person","name":"ada"}`
		agent = `{"kind":"agent","name":"claude"}`
		tool  = `{"kind":"tool","name":"acme"}`
		note  = `"subject":{"kind":"note","text":"x"}`
	)
	deep := strings.Repeat(`{"a":`, 200) + `{"b":1,"B":2}` + strings.Repeat(`}`, 200)
	for name, tc := range map[string]struct {
		payload string
		reason  RefusalReason
	}{
		"who recorded it":                    {`{"actor":` + ada + `,"recorded_by":` + tool + `,` + note + `}`, RefusedActor},
		"who recorded it, null":              {`{"actor":` + ada + `,"recorded_by":null,` + note + `}`, RefusedActor},
		"who recorded it, in capitals":       {`{"actor":` + ada + `,"Recorded_By":` + tool + `,` + note + `}`, RefusedActor},
		"who recorded it, escaped":           {`{"actor":` + ada + `,"\u0072ecorded_by":` + tool + `,` + note + `}`, RefusedActor},
		"who recorded it, then null":         {`{"actor":` + ada + `,"recorded_by":` + tool + `,"recorded_By":null,` + note + `}`, RefusedActor},
		"null, then who recorded it":         {`{"actor":` + ada + `,"recorded_By":null,"recorded_by":` + tool + `,` + note + `}`, RefusedActor},
		"an agent, then a person":            {`{"actor":` + agent + `,"Actor":` + ada + `,` + note + `}`, RefusedUnreadable},
		"a person, then an agent":            {`{"Actor":` + ada + `,"actor":` + agent + `,` + note + `}`, RefusedUnreadable},
		"two actors in one spelling":         {`{"actor":` + agent + `,"actor":` + ada + `,` + note + `}`, RefusedUnreadable},
		"an actor in another spelling alone": {`{"Actor":` + ada + `,` + note + `}`, RefusedUnreadable},
		"a doubled key in the actor":         {`{"actor":{"kind":"agent","name":"claude","Kind":"person"},` + note + `}`, RefusedUnreadable},
		"a doubled key in the subject":       {`{"actor":` + ada + `,"subject":{"kind":"note","text":"x","TEXT":"y"}}`, RefusedUnreadable},
		"a letter that folds to another":     {`{"actor":` + ada + `,"subject":{"kind":"note","\u212aind":"term","text":"x"}}`, RefusedUnreadable},
		"a doubled key in a list":            {`{"actor":` + ada + `,` + note + `,"evidence":[{"path":"a"},{"path":"b","Path":"c"}]}`, RefusedUnreadable},
		"a doubled key far down":             {`{"actor":` + ada + `,` + note + `,"other":` + deep + `}`, RefusedUnreadable},
		"a doubled key after a list":         {`{"actor":` + ada + `,` + note + `,"because":["a",["b"],{}],"Because":[]}`, RefusedUnreadable},
		"one item of an import twice":        {`{"actor":` + ada + `,"import":{"source":"terms","rows":{"api":{},"api":{}}}}`, RefusedUnreadable},
		"the rows of an import twice":        {`{"actor":` + ada + `,"import":{"source":"terms","rows":{},"Rows":{}}}`, RefusedUnreadable},
		"deeper than the reader goes":        {`{"actor":` + ada + `,` + note + `,"other":` + strings.Repeat("[", 10001) + strings.Repeat("]", 10001) + `}`, RefusedUnreadable},
		"null":                               {`null`, RefusedUnreadable},
		"a list":                             {`[]`, RefusedUnreadable},
		"a number":                           {`1`, RefusedUnreadable},
		"a text":                             {`"a"`, RefusedUnreadable},
		"nothing":                            {``, RefusedUnreadable},
		"two values":                         {`{"actor":` + ada + `} {"actor":` + agent + `}`, RefusedUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &memTx{}
			op := shaped(tc.payload)
			_, err := admit(t, tx, person, manager(), op)
			var refused *AdmitError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, tc.reason, refused.Reason)
			assert.Equal(t, op.ID, refused.Op)
			assert.Empty(t, tx.puts, "nothing is stored")
		})
	}
}

// What kapi writes passes: the same key in two objects, an unknown field, and
// an import whose items differ in case alone.
func TestAdmit_TakesAPayloadThatIsOneObject(t *testing.T) {
	rows := map[string]Authorship{"API": {Name: "Ada"}, "Api": {Name: "Grace"}, `\B`: {}, `\b`: {}}
	imported, err := encode(Record{
		Project: admitKey, Actor: person, Kind: KindImport, At: opSeq,
		Import: &ImportSource{Source: ImportTerms, Path: "terms.csv", Count: 4, Rows: rows},
	})
	require.NoError(t, err)
	for name, payload := range map[string]string{
		"an import":        string(imported.Payload),
		"objects in a row": `{"actor":{"kind":"person"},"evidence":[{"path":"a"},{"path":"a"}],"subject":{"kind":"note","text":"x"}}`,
		"an unknown field": `{"actor":{"kind":"person"},"subject":{"kind":"note","text":"x"},"later":{"actor":1,"Recorded_by":{"a":1e999}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Nil(t, checkShape(shaped(payload)))
		})
	}
	assert.Nil(t, checkShape(workspace.Op{Kind: "terms.write", Payload: []byte(`{"a":1,"A":2}`)}), "a store write is read by one reader")
}

// checkShape compares the keys of a map as they are written, and those of
// every other object without regard to case. A payload holds two maps: the
// rows of an import, and the coordinates of a scope, whose axes are named in
// lower case.
func TestCheckShape_KnowsTheMapsOfAPayload(t *testing.T) {
	var maps []string
	seen := map[reflect.Type]bool{}
	var walk func(string, reflect.Type)
	walk = func(path string, x reflect.Type) {
		switch x.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(path, x.Elem())
		case reflect.Map, reflect.Interface:
			maps = append(maps, path)
		case reflect.Struct:
			if seen[x] || x == reflect.TypeFor[time.Time]() {
				return
			}
			seen[x] = true
			for f := range x.Fields() {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if f.IsExported() && name != "-" {
					walk(path+"/"+name, f.Type)
				}
			}
		}
	}
	walk("", reflect.TypeFor[payload]())
	assert.ElementsMatch(t, []string{"/scope/coordinates", "/import/rows"}, maps,
		"a new map needs a place in checkShape when its keys are texts")
}

// foldKey takes two keys for one exactly when Go's reader does.
func TestFoldKey_IsTheReadersOwn(t *testing.T) {
	for _, key := range []string{"task", "TASK", "ta\u017fk", "tas\u212a", "tas-k", "ta_sk", "tásk", "task ", "t\u0131sk"} {
		var into struct {
			Task int `json:"task"`
		}
		name, err := json.Marshal(key)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(`{`+string(name)+`:1}`), &into))
		assert.Equal(t, into.Task == 1, foldKey(key) == foldKey("task"), key)
	}
}

// shaped is a pushed observation that carries payload.
func shaped(payload string) workspace.Op {
	opSeq = opSeq.Add(time.Second)
	return workspace.Op{
		ID: workspace.NewOpID(opSeq, ""), Project: admitKey, At: opSeq,
		Kind: OpKindPrefix + string(KindObserve), Payload: []byte(payload),
	}
}
