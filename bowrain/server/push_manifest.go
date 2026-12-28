package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A push commit body is tens of megabytes: the item list, the tree, the
// decisions and the context objects as base64. Decoding all of it into Go
// values and encoding it again for the worker allocated about nine times the
// body, enough on a server with 1 GiB to be killed after a push. The handler
// therefore decodes what it reads and stores the parts it passes on as the
// bytes the client sent.

// pushPassthroughKeys are the members of a commit body the handler passes to
// the worker, in the order encodePushManifest writes them. Each is a member of
// pushCommitManifest outside pushCommitHead.
var pushPassthroughKeys = [...]string{
	"items", "contexts", "decisions", "writes",
	"block_property_keys", "scope", "tree", "context_objects",
}

// pushManifestWhole is the worker's manifest with every member decoded: what
// the handler decoded and encoded before it passed parts through, and still
// does for a body whose parts cannot be cut out of it faithfully.
type pushManifestWhole struct {
	pushCommitHead

	Items             json.RawMessage               `json:"items"`
	Contexts          json.RawMessage               `json:"contexts"`
	Decisions         json.RawMessage               `json:"decisions"`
	Writes            json.RawMessage               `json:"writes"`
	BlockPropertyKeys []string                      `json:"block_property_keys"`
	Scope             venue.Scope                   `json:"scope"`
	Tree              venue.Tree                    `json:"tree"`
	ContextObjects    []apiclient.ContextObjectWire `json:"context_objects"`
}

// skippedJSON accepts any JSON value and keeps none of it. The syntax of the
// value is checked before it is handed over.
type skippedJSON struct{}

func (*skippedJSON) UnmarshalJSON([]byte) error { return nil }

// pushParts are the passed-through members of a commit body, by key, as the
// body spells them. A member the body does not carry is absent.
type pushParts map[string][]byte

// readPushCommit reads a commit body into the manifest the handler works on,
// and the parts it passes on as sent. The digest is the SHA-256 of the body: a
// commit that arrives again has the same one, whatever the server adds to it.
func readPushCommit(c *echo.Context) (m *pushCommitManifest, parts pushParts, digest string, err error) {
	req := c.Request()
	mediaType, _, _ := strings.Cut(req.Header.Get(echo.HeaderContentType), ";")
	if req.ContentLength == 0 || strings.TrimSpace(mediaType) != echo.MIMEApplicationJSON {
		// Not a JSON body: bound as it always was, and encoded whole.
		var whole pushManifestWhole
		sum := sha256.New()
		req.Body = io.NopCloser(io.TeeReader(req.Body, sum))
		if err := c.Bind(&whole); err != nil {
			return nil, nil, "", err
		}
		m, parts, err = fromWhole(&whole)
		return m, parts, hex.EncodeToString(sum.Sum(nil)), err
	}
	body, err := readCommitBody(req.Body, req.ContentLength)
	if err != nil {
		return nil, nil, "", err
	}
	m, parts, err = decodePushCommit(body)
	sum := sha256.Sum256(body)
	return m, parts, hex.EncodeToString(sum[:]), err
}

// decodePushCommit is readPushCommit over a JSON body already read. As
// requestJSONSerializer does, it decodes the first JSON value and ignores
// anything after it.
func decodePushCommit(body []byte) (*pushCommitManifest, pushParts, error) {
	first := firstValue(body)
	m := &pushCommitManifest{}
	if first == nil || json.Unmarshal(first, m) != nil {
		// The canonical decode, for its error text.
		*m = pushCommitManifest{}
		if err := decodeRequestJSON(bytes.NewReader(body), m); err != nil {
			return nil, nil, err
		}
		first = body
	}
	// The handler does not read the tree. It was decoded for its shape.
	m.Tree = nil
	parts, ok := cutPushParts(first)
	if !ok {
		// A part the decoder would merge or fold from other members than the
		// one cut out: decode the body whole, as before.
		var whole pushManifestWhole
		if err := decodeRequestJSON(bytes.NewReader(body), &whole); err != nil {
			return nil, nil, err
		}
		return fromWhole(&whole)
	}
	return m, parts, nil
}

// fromWhole splits a manifest decoded whole into the handler's view and the
// parts it passes on, each encoded as encoding the whole manifest would.
func fromWhole(whole *pushManifestWhole) (*pushCommitManifest, pushParts, error) {
	m := &pushCommitManifest{
		pushCommitHead:    whole.pushCommitHead,
		BlockPropertyKeys: whole.BlockPropertyKeys,
		Scope:             whole.Scope,
		ContextObjects:    whole.ContextObjects,
	}
	parts := pushParts{}
	for k, v := range map[string]any{
		"items": whole.Items, "contexts": whole.Contexts, "decisions": whole.Decisions,
		"writes": whole.Writes, "block_property_keys": whole.BlockPropertyKeys,
		"scope": whole.Scope, "tree": whole.Tree, "context_objects": whole.ContextObjects,
	} {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, nil, echo.ErrBadRequest.Wrap(err)
		}
		parts[k] = b
	}
	return m, parts, nil
}

// commitBodyFirstRead is the most readCommitBody allocates before any byte of
// the body has arrived.
const commitBodyFirstRead = 1 << 20

// commitBodyGrowth is how many times the bytes already read the buffer grows
// to when it fills. Four keeps the buffers an honest 44 MB body passes through
// to about half again its size, and holds what a client that stops sending
// can make the server allocate to four times what it sent.
const commitBodyGrowth = 4

// readCommitBody reads the request body into one buffer. The buffer grows
// with the bytes that arrive: it starts at no more than commitBodyFirstRead,
// grows to commitBodyGrowth times its size when full, and stops at the
// declared length (plus the byte that shows the end), so an honest body ends
// in a buffer of its own size. A declared length is never allocated ahead of
// the bytes: a client that declares the body limit and sends a few bytes costs
// one small buffer. The server's body limit bounds what is read.
func readCommitBody(r io.Reader, declared int64) ([]byte, error) {
	want := int64(commitBodyFirstRead)
	if declared > 0 {
		want = min(declared+1, want)
	}
	buf := make([]byte, 0, int(want))
	for {
		if len(buf) == cap(buf) {
			next := int64(commitBodyGrowth * cap(buf))
			if end := declared + 1; declared > 0 && int64(len(buf)) < end && next > end {
				next = end
			}
			buf = slices.Grow(buf, int(next)-len(buf))
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if errors.Is(err, io.EOF) {
			return buf, nil
		}
		if err != nil {
			return nil, requestBodyError(err)
		}
	}
}

// encodePushManifest encodes the manifest the worker reads: the handler's
// members, then each passed-through part as the body carried it, or null when
// it did not, which is how the zero value of every such member encodes.
func encodePushManifest(head *pushCommitHead, parts pushParts) ([]byte, error) {
	enc, err := json.Marshal(head)
	if err != nil {
		return nil, err
	}
	if len(enc) < 2 || enc[len(enc)-1] != '}' {
		return nil, errors.New("encode push manifest: head is not an object")
	}
	size := len(enc)
	for _, k := range pushPassthroughKeys {
		size += len(k) + 4 + max(len(parts[k]), len("null"))
	}
	out := make([]byte, 0, size)
	out = append(out, enc[:len(enc)-1]...)
	for i, k := range pushPassthroughKeys {
		if i > 0 || len(enc) > 2 {
			out = append(out, ',')
		}
		out = append(out, '"')
		out = append(out, k...)
		out = append(out, '"', ':')
		if v, ok := parts[k]; ok {
			out = append(out, v...)
		} else {
			out = append(out, "null"...)
		}
	}
	out = append(out, '}')
	return out, nil
}

// firstValue returns the first JSON value in data, with the whitespace before
// it, or nil when it does not find one that ends.
func firstValue(data []byte) []byte {
	end := skipValue(data, skipSpace(data, 0))
	if end < 0 {
		return nil
	}
	return data[:end]
}

// cutPushParts returns the passed-through members of a JSON object, as slices
// of it. It reports false when a part cannot be cut out faithfully: a member
// named twice, or one the decoder would match to a passed-through field
// without its name being spelled exactly as the field's.
//
// The object has already decoded, so it is valid JSON. Anything it cannot
// walk is reported as false rather than guessed at.
func cutPushParts(object []byte) (pushParts, bool) {
	parts := make(pushParts, len(pushPassthroughKeys))
	ok := eachMember(object, func(rawKey, value []byte) bool {
		if bytes.IndexByte(rawKey, '\\') >= 0 {
			// An escaped name may spell a passed-through key.
			var name string
			quoted := append(append([]byte{'"'}, rawKey...), '"')
			if err := json.Unmarshal(quoted, &name); err != nil {
				return false
			}
			return !foldsTo(name, false)
		}
		for _, k := range pushPassthroughKeys {
			if string(rawKey) == k {
				if _, dup := parts[k]; dup {
					return false
				}
				parts[k] = value
				return true
			}
		}
		return !foldsTo(string(rawKey), true)
	})
	if !ok {
		return nil, false
	}
	return parts, true
}

// foldsTo reports whether the decoder would match a member name to a
// passed-through field: case-insensitively, and, when inexact is set, only
// where the name is not the field's exactly.
func foldsTo(name string, inexact bool) bool {
	for _, k := range pushPassthroughKeys {
		if inexact && name == k {
			continue
		}
		if strings.EqualFold(name, k) {
			return true
		}
	}
	return false
}

// eachMember calls fn with the raw name (between its quotes) and the raw
// value of each member of the JSON object in data, in order. It stops and
// reports false when fn does, or when data is not an object it can walk.
func eachMember(data []byte, fn func(rawKey, value []byte) bool) bool {
	i := skipSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return false
	}
	i = skipSpace(data, i+1)
	if i < len(data) && data[i] == '}' {
		return true
	}
	for i < len(data) {
		if data[i] != '"' {
			return false
		}
		end := skipString(data, i)
		if end < 0 {
			return false
		}
		key := data[i+1 : end-1]
		i = skipSpace(data, end)
		if i >= len(data) || data[i] != ':' {
			return false
		}
		i = skipSpace(data, i+1)
		vEnd := skipValue(data, i)
		if vEnd < 0 {
			return false
		}
		if !fn(key, data[i:vEnd]) {
			return false
		}
		i = skipSpace(data, vEnd)
		if i >= len(data) {
			return false
		}
		switch data[i] {
		case ',':
			i = skipSpace(data, i+1)
		case '}':
			return true
		default:
			return false
		}
	}
	return false
}

func skipSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// skipString returns the index just past the string starting at data[i], or
// -1 when it does not close.
func skipString(data []byte, i int) int {
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return -1
}

// skipValue returns the index just past the value starting at data[i], or -1
// when it does not end.
func skipValue(data []byte, i int) int {
	if i >= len(data) {
		return -1
	}
	switch data[i] {
	case '"':
		return skipString(data, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(data); j++ {
			switch data[j] {
			case '"':
				end := skipString(data, j)
				if end < 0 {
					return -1
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1
				}
			}
		}
		return -1
	default:
		j := i
		for j < len(data) {
			switch data[j] {
			case ',', '}', ']', ' ', '\t', '\n', '\r', '{', '[', '"':
				return j
			}
			j++
		}
		return j
	}
}

// contextHeadFields are the members of pushCommitHead a commit of context
// alone may carry: the terms part, which admission judges where each edit
// lands, the governance assertion (ExpectedRef), which writes nothing, and
// the members the handler sets from the request and never takes from the
// client. Every other member of the head is content, so a member added to the
// head later needs manage_files until it is listed here
// (TestPushCarriesContent_EveryHeadFieldIsClassified).
var contextHeadFields = map[string]bool{
	"ProjectID": true, "Stream": true, "WorkspaceSlug": true, "ExpectedRef": true,
	"ActorID": true, "ActorName": true, "ActorTool": true, "ActorTokenID": true, "ActorClaim": true,
	"Principal": true, "ActorReview": true,
	"Terms": true, "TermsAuthor": true, "TermsOnBehalfOf": true,
	"ContextKey": true, "ContextOperations": true,
}

// contextParts are the passed-through members of a commit body a commit of
// context alone may carry. Every other part is content.
var contextParts = map[string]bool{"context_objects": true}

// pushCarriesContent reports whether a commit carries anything beside its
// context ledger part and its terms part. That is any member of the head that
// contextHeadFields does not list, such as chunks, an upload or a content
// model epoch. It is also any part contextParts does not list, such as items,
// decisions or a scope. A member that is zero, null or empty carries nothing.
func pushCarriesContent(m *pushCommitManifest, parts pushParts) bool {
	head := reflect.ValueOf(m.pushCommitHead)
	for i := range head.NumField() {
		if !contextHeadFields[head.Type().Field(i).Name] && carries(head.Field(i)) {
			return true
		}
	}
	for key, value := range parts {
		if !contextParts[key] && !emptyJSON(value) {
			return true
		}
	}
	return false
}

// carries reports whether a member of the head holds a value: raw JSON that
// is not empty (emptyJSON), a slice or map with an element, or any other
// value that is not its zero.
func carries(v reflect.Value) bool {
	if raw, ok := reflect.TypeAssert[json.RawMessage](v); ok {
		return !emptyJSON(raw)
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		return v.Len() > 0
	}
	return !v.IsZero()
}

// emptyJSON reports a JSON value that carries nothing: absent, null, or an
// empty array or object.
func emptyJSON(value []byte) bool {
	switch string(bytes.TrimSpace(value)) {
	case "", "null", "[]", "{}":
		return true
	}
	return false
}
