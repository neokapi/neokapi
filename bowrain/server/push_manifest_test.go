package server

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// legacyPushManifest is what the commit handler stored before it passed the
// raw parts through: the body decoded whole, then encoded whole.
func legacyPushManifest(t *testing.T, body []byte) []byte {
	t.Helper()
	var m pushManifestWhole
	require.NoError(t, decodeRequestJSON(bytes.NewReader(body), &m))
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

// currentPushManifest is what the handler stores now.
func currentPushManifest(t *testing.T, body []byte) []byte {
	t.Helper()
	m, parts, err := decodePushCommit(body)
	require.NoError(t, err)
	out, err := encodePushManifest(&m.pushCommitHead, parts)
	require.NoError(t, err)
	return out
}

// workerView decodes a stored manifest as the worker does, with every raw
// part compacted, so two manifests that differ only in whitespace compare
// equal.
func workerView(t *testing.T, stored []byte) pushManifestWhole {
	t.Helper()
	var m pushManifestWhole
	require.NoError(t, json.Unmarshal(stored, &m), "%s", stored)
	compact := func(raw json.RawMessage) json.RawMessage {
		if raw == nil {
			return nil
		}
		var b bytes.Buffer
		require.NoError(t, json.Compact(&b, raw))
		return b.Bytes()
	}
	m.Items, m.Contexts, m.Decisions, m.Writes, m.Terms =
		compact(m.Items), compact(m.Contexts), compact(m.Decisions), compact(m.Writes), compact(m.Terms)
	return m
}

func samplePushBody(t *testing.T) map[string]any {
	t.Helper()
	blob := []byte("a context blob")
	return map[string]any{
		"upload_id":  "up-1",
		"project_id": "client-says",
		"stream":     "main",
		"chunks":     []map[string]any{{"index": 0, "content_type": "blocks", "hash": "h1", "record_count": 3, "byte_size": 120}},
		"items":      []map[string]any{{"name": "a.md", "hash": "x"}, {"name": "b.md", "hash": "y"}},
		"actor_id":   "client-actor",
		"contexts":   []map[string]any{{"name": "docs", "context": map[string]string{"product": "kapi"}}},
		"decisions":  []map[string]any{{"item": "a.md", "unit": "u1", "status": "translated"}},
		"writes":     []map[string]any{{"item": "a.md", "unit": "u1", "locale": "nb"}},
		"expected_ref": map[string]any{
			"decisions": "d1",
		},
		"block_property_keys": []string{"file", "key"},
		"scope":               venue.Scope{"docs/"},
		"tree":                venue.Tree{"docs/a.md": {Path: "docs/a.md"}},
		"content_model_epoch": 3,
		"settings":            map[string]string{"converge_policy": "manual"},
		"terms":               nil,
		"context_objects": []apiclient.ContextObjectWire{
			{Name: workspace.BlobObjectName(workspace.BlobAddress(blob)), Data: blob},
		},
		"context_key": "client-key",
	}
}

func marshalBody(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// The worker reads the same manifest from the stored bytes as it read when
// the handler decoded and encoded the whole body, for every shape of body:
// parts present, absent and null, members in any order, whitespace, and the
// spellings the decoder folds onto a field.
func TestPushManifest_WorkerReadsTheSameManifest(t *testing.T) {
	full := marshalBody(t, samplePushBody(t))

	absent := samplePushBody(t)
	for _, k := range []string{"items", "tree", "context_objects", "writes"} {
		delete(absent, k)
	}
	nulls := samplePushBody(t)
	for _, k := range pushPassthroughKeys {
		nulls[k] = nil
	}
	var indented bytes.Buffer
	require.NoError(t, json.Indent(&indented, full, "", "  "))

	cases := []struct {
		name     string
		body     []byte
		passthru bool
	}{
		{"full", full, true},
		{"absent parts", marshalBody(t, absent), true},
		{"null parts", marshalBody(t, nulls), true},
		{"empty object", []byte(`{}`), true},
		{"indented", indented.Bytes(), true},
		{"trailing value ignored", append(append([]byte{}, full...), []byte(` {"items":[9]}`)...), true},
		{"strings holding braces", []byte(`{"items":[{"name":"a}\"]{["}],"tree":{"x}":{"path":"]"}},"stream":"s"}`), true},
		{"numbers and literals", []byte(`{"items":12.5e3,"writes":true,"decisions":false,"contexts":null,"content_model_epoch":2}`), true},
		{"duplicate part", []byte(`{"items":[1],"items":[2]}`), false},
		{"duplicate tree merges", []byte(`{"tree":{"a":{"path":"a"}},"tree":{"b":{"path":"b"}}}`), false},
		{"folded name", []byte(`{"Items":[1],"items":[2],"TREE":{"a":{"path":"a"}}}`), false},
		{"escaped name", []byte(`{"\u0069tems":[1]}`), false},
		{"escaped head name", []byte(`{"\u0073tream":"x","items":[1]}`), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, cut := cutPushParts(firstValue(tc.body))
			assert.Equal(t, tc.passthru, cut, "parts cut from the body")
			got := currentPushManifest(t, tc.body)
			assert.Equal(t, workerView(t, legacyPushManifest(t, tc.body)), workerView(t, got))
		})
	}
}

// A body the handler refused before is refused with the same error.
func TestPushManifest_RefusesWhatTheWholeDecodeRefused(t *testing.T) {
	for _, body := range []string{
		`{"tree":5}`,
		`{"scope":"docs/"}`,
		`{"context_objects":[{"name":"x","data":"not base64!"}]}`,
		`{"chunks":{}}`,
		`{"items":[1,}`,
		`[1,2]`,
	} {
		var legacy pushCommitManifest
		want := decodeRequestJSON(strings.NewReader(body), &legacy)
		require.Error(t, want, body)
		_, _, got := decodePushCommit([]byte(body))
		require.Error(t, got, body)
		assert.Equal(t, want.Error(), got.Error(), body)
	}
}

// Every field of the manifest is either the handler's or passed through, so
// a field added to one half cannot fall out of the stored manifest.
func TestPushManifest_EveryFieldIsEncoded(t *testing.T) {
	head := map[string]bool{}
	ht := reflect.TypeFor[pushCommitHead]()
	for f := range ht.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		head[name] = true
	}
	for _, mt := range []reflect.Type{reflect.TypeFor[pushCommitManifest](), reflect.TypeFor[pushManifestWhole]()} {
		checkHalves(t, mt, head)
	}
}

func checkHalves(t *testing.T, mt reflect.Type, head map[string]bool) {
	t.Helper()
	passthru := map[string]bool{}
	for _, k := range pushPassthroughKeys {
		passthru[k] = true
	}
	for f := range mt.Fields() {
		if f.Anonymous {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		assert.True(t, passthru[name], "field %s is neither in the head nor passed through", name)
		assert.False(t, head[name], "field %s is in both halves", name)
		delete(passthru, name)
	}
	assert.Empty(t, passthru, "passed-through keys with no manifest field")
}

// largePushBody is a commit body of about size bytes shaped like a real one:
// most of it context objects in base64, then items and a tree.
func largePushBody(t *testing.T, size int) []byte {
	t.Helper()
	body := samplePushBody(t)
	var objects []apiclient.ContextObjectWire
	var items []map[string]string
	tree := venue.Tree{}
	for range size / 2 / 48_000 {
		data := make([]byte, 32_000)
		_, _ = rand.Read(data)
		objects = append(objects, apiclient.ContextObjectWire{
			Name: workspace.BlobObjectName(workspace.BlobAddress(data)), Data: data,
		})
	}
	for n := range size / 2 / 200 {
		path := fmt.Sprintf("docs/section-%d/page-%d.md", n/50, n)
		items = append(items, map[string]string{"name": path, "hash": fmt.Sprintf("%064d", n)})
		if n%4 == 0 {
			tree[path] = venue.TreeItem{Path: path}
		}
	}
	body["context_objects"], body["items"], body["tree"] = objects, items, tree
	return marshalBody(t, body)
}

// allocatedBy reports the bytes fn allocates.
func allocatedBy(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Reading a commit body and encoding the worker's manifest allocates a small
// multiple of the body, rather than the nine it took to decode every part and
// encode it again. The body is read into buffers that grow with the bytes
// that arrive (readCommitBody), which costs up to twice the body at this size;
// decoding the context objects and writing the manifest cost about two more.
// Decoding and encoding the passed-through parts again goes over the bound.
func TestPushManifest_AllocatesInProportionToTheBody(t *testing.T) {
	body := largePushBody(t, 8<<20)
	var stored []byte
	got := allocatedBy(func() {
		buf, err := readCommitBody(bytes.NewReader(body), int64(len(body)))
		require.NoError(t, err)
		m, parts, err := decodePushCommit(buf)
		require.NoError(t, err)
		stored, err = encodePushManifest(&m.pushCommitHead, parts)
		require.NoError(t, err)
	})
	legacy := allocatedBy(func() { _ = legacyPushManifest(t, body) })
	ratio := float64(got) / float64(len(body))
	t.Logf("body %d bytes: allocated %.2fx (decode-and-encode %.2fx)", len(body), ratio, float64(legacy)/float64(len(body)))
	// The race build's instrumentation allocates more: measured 5.12x there
	// against 3.86x in a normal build (#4110).
	bound := 5.0
	if raceBuild {
		bound = 6.0
	}
	assert.Less(t, ratio, bound, "allocations relative to the body")
	assert.Equal(t, workerView(t, legacyPushManifest(t, body)), workerView(t, stored))
}

// A declared length is not allocated ahead of the bytes: a body that claims
// the body limit and carries a kilobyte costs about the first read, and a body
// that claims less than it carries is still read whole.
func TestReadCommitBody_FollowsTheBytesRead(t *testing.T) {
	small := bytes.Repeat([]byte("x"), 1024)
	var got []byte
	allocated := allocatedBy(func() {
		var err error
		got, err = readCommitBody(bytes.NewReader(small), requestBodyLimit)
		require.NoError(t, err)
	})
	assert.Equal(t, small, got)
	assert.LessOrEqual(t, allocated, uint64(commitBodyFirstRead+64<<10), "a false length allocates no more than the first read")

	large := bytes.Repeat([]byte("y"), 3*commitBodyFirstRead+17)
	for _, declared := range []int64{0, 10, int64(len(large)), requestBodyLimit} {
		got, err := readCommitBody(iotest.HalfReader(bytes.NewReader(large)), declared)
		require.NoError(t, err)
		assert.Equal(t, large, got, "declared %d", declared)
	}

	// An honest length ends in a buffer of the body's own size.
	honest := allocatedBy(func() {
		_, err := readCommitBody(bytes.NewReader(large), int64(len(large)))
		require.NoError(t, err)
	})
	// Measured 2.005x under the race detector (#4110).
	honestBound := 2.0
	if raceBuild {
		honestBound = 2.25
	}
	assert.Less(t, float64(honest)/float64(len(large)), honestBound)
}

// A commit of context alone needs no manage_files, so every member of the
// head that is not listed as context counts as content: a member added to the
// head later included, until someone lists it. Each member is set alone to a
// value that is not its zero and the commit is classified.
func TestPushCarriesContent_EveryHeadFieldIsClassified(t *testing.T) {
	head := reflect.TypeFor[pushCommitHead]()
	fields := map[string]bool{}
	for i := range head.NumField() {
		f := head.Field(i)
		fields[f.Name] = true
		t.Run(f.Name, func(t *testing.T) {
			m := &pushCommitManifest{}
			v := reflect.ValueOf(&m.pushCommitHead).Elem().Field(i)
			fillNonZero(t, v)
			require.True(t, carries(v), "%s: the filled value reads as empty", f.Name)
			assert.Equal(t, !contextHeadFields[f.Name], pushCarriesContent(m, nil),
				"%s: a commit carrying only it is content unless contextHeadFields lists it", f.Name)
		})
	}
	for name := range contextHeadFields {
		assert.True(t, fields[name], "contextHeadFields lists %s, which pushCommitHead does not hold", name)
	}
	assert.False(t, pushCarriesContent(&pushCommitManifest{}, nil), "an empty commit carries nothing")
}

// Every passed-through part but the context ledger is content.
func TestPushCarriesContent_EveryPartButTheLedgerIsContent(t *testing.T) {
	for _, key := range pushPassthroughKeys {
		got := pushCarriesContent(&pushCommitManifest{}, pushParts{key: []byte(`[1]`)})
		assert.Equal(t, !contextParts[key], got, "part %s", key)
		assert.False(t, pushCarriesContent(&pushCommitManifest{}, pushParts{key: []byte(`null`)}), "an empty part %s carries nothing", key)
	}
	assert.True(t, pushCarriesContent(&pushCommitManifest{}, pushParts{"a_part_added_later": []byte(`{"a":1}`)}),
		"a part nobody listed is content")
}

// fillNonZero sets v to a value that is not its zero.
func fillNonZero(t *testing.T, v reflect.Value) {
	t.Helper()
	if v.Type() == reflect.TypeFor[json.RawMessage]() {
		v.SetBytes([]byte(`{"a":1}`))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		key := reflect.New(v.Type().Key()).Elem()
		fillNonZero(t, key)
		m.SetMapIndex(key, reflect.New(v.Type().Elem()).Elem())
		v.Set(m)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Struct:
		for _, field := range v.Fields() {
			if field.CanSet() {
				fillNonZero(t, field)
				return
			}
		}
		t.Fatalf("no settable member of %s", v.Type())
	default:
		t.Fatalf("fillNonZero does not set a %s", v.Kind())
	}
}
