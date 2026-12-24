package server

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// What the web app sends, recorded from y-websocket 3.1 and y-protocols 1.0.7.
// The client's own id is 0xdeadbeef.
var webFrames = map[string]string{
	// The document state a client offers when its socket opens.
	"document": "00000100",
	// Its first message about itself.
	"joined": "016301effdb6f50d015b7b22757365724964223a22752d616461222c226e616d65223a22416461222c2261766174617255726c223a2268747470733a2f2f63646e2e6578616d706c652f6164612e706e67222c22636f6c6f72223a2223663433663565227d",
	// The block b-42 selected.
	"selected": "017a01effdb6f50d02727b22757365724964223a22752d616461222c226e616d65223a22416461222c2261766174617255726c223a2268747470733a2f2f63646e2e6578616d706c652f6164612e706e67222c22636f6c6f72223a2223663433663565222c2273656c6563746564426c6f636b223a22622d3432227d",
	// The same after it repeats what it heard about client 7.
	"both": "019c010207031f7b22757365724964223a22752d62656e222c226e616d65223a2242656e227deffdb6f50d02727b22757365724964223a22752d616461222c226e616d65223a22416461222c2261766174617255726c223a2268747470733a2f2f63646e2e6578616d706c652f6164612e706e67222c22636f6c6f72223a2223663433663565222c2273656c6563746564426c6f636b223a22622d3432227d",
	// Its last message.
	"left": "010c01effdb6f50d02046e756c6c",
}

func webFrame(t *testing.T, name string) []byte {
	t.Helper()
	b, err := hex.DecodeString(webFrames[name])
	require.NoError(t, err)
	return b
}

// clientSays is an awareness message with one entry for each state in turn.
func clientSays(entries ...any) []byte {
	body := binary.AppendUvarint(nil, uint64(len(entries)/2))
	for i := 0; i < len(entries); i += 2 {
		state := entries[i+1].(string)
		body = binary.AppendUvarint(body, uint64(entries[i].(int)))
		body = binary.AppendUvarint(body, 1)
		body = append(binary.AppendUvarint(body, uint64(len(state))), state...)
	}
	return append(binary.AppendUvarint([]byte{presenceKind}, uint64(len(body))), body...)
}

func TestPresenceReader_ReadsTheWebApp(t *testing.T) {
	var reader presenceReader
	_, ok := reader.read(webFrame(t, "document"))
	assert.False(t, ok, "a document message is not read")
	for _, tc := range []struct {
		frame string
		want  presenceReport
	}{
		{"joined", presenceReport{}},
		{"selected", presenceReport{block: "b-42"}},
		{"both", presenceReport{block: "b-42"}},
		{"left", presenceReport{away: true}},
	} {
		got, ok := reader.read(webFrame(t, tc.frame))
		assert.True(t, ok, tc.frame)
		assert.Equal(t, tc.want, got, tc.frame)
	}
}

// A message that is cut off, says nothing about its sender or is not in the
// format is not read, and the reader reads the next one.
func TestPresenceReader_IgnoresWhatItCannotRead(t *testing.T) {
	malformed := map[string][]byte{
		"empty":                   {},
		"another kind":            append([]byte{3}, webFrame(t, "joined")[1:]...),
		"text":                    []byte("hello"),
		"no entries":              {1, 1, 0},
		"many entries, none sent": {1, 9, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
		"a number without an end": slices.Repeat([]byte{0xff}, 32),
		"a length past the end":   {1, 0xff, 0x7f, 1, 1, 1},
		"a state past the end":    {1, 5, 1, 9, 1, 0x7f, '{'},
		"a state that is no JSON": clientSays(9, "{"),
		"a state that is a list":  clientSays(9, "[]"),
		"a block that is no text": clientSays(9, `{"selectedBlock":{"id":"b-42"}}`),
	}
	for name, frame := range webFrames {
		for n := range len(frame) / 2 {
			malformed["the first bytes of "+name+": "+frame[:2*n]] = webFrame(t, name)[:n]
		}
	}
	for name, msg := range malformed {
		var reader presenceReader
		_, ok := reader.read(msg)
		assert.False(t, ok, name)
		_, ok = reader.read(webFrame(t, "joined"))
		assert.True(t, ok, name)
		_, ok = reader.read(msg)
		assert.False(t, ok, name)
	}

	var reader presenceReader
	_, ok := reader.read(webFrame(t, "joined"))
	require.True(t, ok)
	_, ok = reader.read(clientSays(7, `{"selectedBlock":"b-1"}`))
	assert.False(t, ok, "an entry about somebody else")
	for _, block := range []string{strings.Repeat("b", presenceMaxBlock+1), `b\u0000`} {
		report, ok := reader.read(clientSays(0xdeadbeef, `{"selectedBlock":"`+block+`"}`))
		assert.True(t, ok)
		assert.Equal(t, presenceReport{}, report)
	}
}

// The server's messages are the ones y-protocols writes for the same entries.
func TestPresenceMessage(t *testing.T) {
	const id = 1<<32 + 7
	assert.Equal(t, "013d01878080801003357b22757365724964223a22752d62656e222c226e616d65223a2242656e222c2273656c6563746564426c6f636b223a22622d31227d",
		hex.EncodeToString(presenceMessage(id, 3, &presentPerson{UserID: "u-ben", Name: "Ben", SelectedBlock: "b-1"})))
	assert.Equal(t, "010c01878080801004046e756c6c", hex.EncodeToString(presenceMessage(id, 4, nil)))
	assert.Equal(t, "010100", hex.EncodeToString(presenceHeard()))
	for range 100 {
		assert.Greater(t, newPresenceID(), uint64(1<<32-1), "no client draws the id")
		assert.Less(t, newPresenceID(), uint64(1<<53), "a client reads the id exactly")
	}
}

// heard is one entry a client receives. who is nil for a person who has left.
type heard struct {
	id, clock uint64
	who       map[string]string
}

// present is a client in a document, with everything it receives.
type present struct {
	conn  *websocket.Conn
	about chan heard
	// answers counts the server's answers to the client's own messages.
	answers chan struct{}
	over    chan websocket.StatusCode
}

// presentAt opens the presence socket of a document of the feeds project.
func (e *openEnv) presentAt(t *testing.T, who, item string) *present {
	t.Helper()
	return e.presentOn(t, who, "main", item)
}

// presentOn is presentAt on a stream.
func (e *openEnv) presentOn(t *testing.T, who, stream, item string) *present {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+"/api/v1/"+e.ws+"/"+e.feeds+"/collab/"+stream+"?item="+item+"&locale=fr",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + e.jwts[who]}}})
	require.NoError(t, err)
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	p := &present{conn: conn, about: make(chan heard, 100), answers: make(chan struct{}, 100), over: make(chan websocket.StatusCode, 1)}
	go func() {
		for {
			_, msg, err := conn.Read(ctx)
			if err != nil {
				p.over <- websocket.CloseStatus(err)
				return
			}
			if string(msg) == string(presenceHeard()) {
				p.answers <- struct{}{}
				continue
			}
			_, body, _ := cutUvarint(msg)
			body, _, _ = cutBytes(body)
			var h heard
			var state []byte
			_, body, _ = cutUvarint(body)
			h.id, body, _ = cutUvarint(body)
			h.clock, body, _ = cutUvarint(body)
			state, _, _ = cutBytes(body)
			_ = json.Unmarshal(state, &h.who)
			p.about <- h
		}
	}()
	return p
}

func (p *present) send(t *testing.T, msg []byte) {
	t.Helper()
	require.NoError(t, p.conn.Write(t.Context(), websocket.MessageBinary, msg))
}

// says sends a message the server answers, and waits for the answer.
func (p *present) says(t *testing.T, msg []byte) {
	t.Helper()
	p.send(t, msg)
	select {
	case <-p.answers:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the server did not answer")
	}
}

// hears returns the next thing the client is told about somebody.
func (p *present) hears(t *testing.T) heard {
	t.Helper()
	select {
	case h := <-p.about:
		return h
	case <-time.After(5 * time.Second):
		require.Fail(t, "nothing was heard")
		return heard{}
	}
}

// hearsNothing requires that the client was told nothing more. Call it after
// says, which the server answers once the others are told.
func (p *present) hearsNothing(t *testing.T) {
	t.Helper()
	select {
	case h := <-p.about:
		assert.Failf(t, "heard", "%v", h)
	case <-time.After(50 * time.Millisecond):
	}
}

// presentEnv is a server where the owner is Ada, with a picture, and the member
// is Ben. It returns the ids of a block of en.json and of one of other.json.
func presentEnv(t *testing.T) (env *openEnv, here, elsewhere string) {
	t.Helper()
	env = newOpenEnv(t)
	for who, name := range map[string]string{"owner": "Ada Lovelace", "member": "Ben"} {
		u, err := env.srv.AuthStore.GetUser(t.Context(), env.userID(t, who))
		require.NoError(t, err)
		u.Name, u.AvatarURL = name, "https://cdn.example/"+strings.ToLower(name[:3])+".png"
		require.NoError(t, env.srv.AuthStore.UpdateUser(t.Context(), u))
	}
	ids := map[string]string{}
	for _, item := range []string{"en.json", "other.json"} {
		require.NoError(t, env.srv.ContentStore.StoreBlocksForItem(t.Context(), env.feeds, "main", item, []*model.Block{model.NewBlock("title", "Title of "+item)}))
		blocks, err := env.srv.ContentStore.(*bstore.PostgresStore).ItemBlocks(t.Context(), env.feeds, "main", item, nil)
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		ids[item] = blocks[0].Block.ID
	}
	return env, ids["en.json"], ids["other.json"]
}

// Two people in one document see each other's name, picture and selected block,
// as the server knows them, whatever their clients say. Somebody who may not
// view the project is not let in.
func TestPresence_TheServerSaysWhoIsHere(t *testing.T) {
	env, here, elsewhere := presentEnv(t)
	env.ofTheGuide(t)
	ada := map[string]string{"userId": env.userID(t, "owner"), "name": "Ada Lovelace", "avatarUrl": "https://cdn.example/ada.png"}
	ben := map[string]string{"userId": env.userID(t, "member"), "name": "Ben", "avatarUrl": "https://cdn.example/ben.png"}
	at := func(who map[string]string, block string) map[string]string {
		who = maps.Clone(who)
		who["selectedBlock"] = block
		return who
	}

	a := env.presentAt(t, "owner", "en.json")
	a.says(t, webFrame(t, "joined"))
	b := env.presentAt(t, "member", "en.json")
	first := b.hears(t)
	assert.Equal(t, ada, first.who, "who is there is told at once")
	b.says(t, clientSays(7, `{"userId":"`+ada["userId"]+`","name":"Ada Lovelace","avatarUrl":"https://elsewhere.example/x.png","role":"owner"}`))
	assert.Equal(t, ben, a.hears(t).who, "not the name and the picture the client sent")

	other := env.presentAt(t, "member", "other.json")
	other.says(t, clientSays(8, `{}`))

	for _, tc := range []struct {
		name string
		msg  []byte
		want map[string]string
	}{
		{"a block of the document", clientSays(0xdeadbeef, `{"selectedBlock":"`+here+`"}`), at(ada, here)},
		{"a block of another document", clientSays(0xdeadbeef, `{"selectedBlock":"`+elsewhere+`"}`), ada},
		{"the block again", clientSays(0xdeadbeef, `{"selectedBlock":"`+here+`"}`), at(ada, here)},
		{"a block that does not exist", clientSays(0xdeadbeef, `{"selectedBlock":"b-42"}`), ada},
		{"a state about somebody else beside its own", clientSays(7, `null`, 0xdeadbeef, `{"selectedBlock":"`+here+`"}`), at(ada, here)},
	} {
		a.says(t, tc.msg)
		got := b.hears(t)
		assert.Equal(t, tc.want, got.who, tc.name)
		assert.Equal(t, first.id, got.id, tc.name)
		assert.Greater(t, got.clock, first.clock, tc.name)
		first = got
	}

	for _, msg := range [][]byte{
		webFrame(t, "document"), {3}, {}, []byte("not presence"), clientSays(7, `{"name":"Somebody"}`), clientSays(0xdeadbeef, `{`),
	} {
		a.send(t, msg)
	}
	a.says(t, clientSays(0xdeadbeef, `{}`))
	assert.Equal(t, ada, b.hears(t).who, "the messages before it reached nobody")
	b.hearsNothing(t)
	a.hearsNothing(t)
	other.hearsNothing(t)

	_, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(env.url, "http")+"/api/v1/"+env.ws+"/"+env.feeds+"/collab/main?item=en.json&locale=fr",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + env.jwts["guest"]}}})
	require.Error(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	b.hearsNothing(t)
}

// The same document on two streams is two rooms. A selected block is looked up on
// the stream the person has open.
func TestPresence_EachStreamIsItsOwnRoom(t *testing.T) {
	env, _, _ := presentEnv(t)
	cs := env.srv.ContentStore.(*bstore.PostgresStore)
	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: env.feeds, Name: "feature", Parent: "main"}))
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), env.feeds, "feature", "new.json", []*model.Block{model.NewBlock("title", "New")}))
	blocks, err := cs.ItemBlocks(t.Context(), env.feeds, "feature", "new.json", nil)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	says := clientSays(7, `{"selectedBlock":"`+blocks[0].Block.ID+`"}`)

	onMain, onFeature := env.presentAt(t, "owner", "new.json"), env.presentOn(t, "member", "feature", "new.json")
	onMain.says(t, says)
	onFeature.says(t, says)
	onMain.hearsNothing(t)
	onFeature.hearsNothing(t)

	assert.Empty(t, env.presentAt(t, "member", "new.json").hears(t).who["selectedBlock"], "main does not have the block")
	assert.Equal(t, blocks[0].Block.ID, env.presentOn(t, "owner", "feature", "new.json").hears(t).who["selectedBlock"])
}

// The others hear at once that somebody has left: when the client says so, when
// its socket ends, and when the server ends it because the person may no longer
// view the project.
func TestPresence_TheOthersHearWhoLeft(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, env *openEnv, member *present)
	}{
		{"the client says so", func(t *testing.T, _ *openEnv, member *present) { member.says(t, webFrame(t, "left")) }},
		{"the socket ends", func(t *testing.T, _ *openEnv, member *present) { require.NoError(t, member.conn.CloseNow()) }},
		{"the project is withheld", func(t *testing.T, env *openEnv, member *present) {
			env.shutOut(t)
			assert.Equal(t, closeAccessEnded, <-member.over)
		}},
		{"a message is too long", func(t *testing.T, _ *openEnv, member *present) {
			member.send(t, clientSays(0xdeadbeef, `{"selectedBlock":"`+strings.Repeat("b", presenceMaxBytes)+`"}`))
			assert.Equal(t, websocket.StatusMessageTooBig, <-member.over)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, _, _ := presentEnv(t)
			owner := env.presentAt(t, "owner", "en.json")
			owner.says(t, clientSays(1, `{}`))
			member := env.presentAt(t, "member", "en.json")
			member.says(t, webFrame(t, "joined"))
			came := owner.hears(t)
			require.Equal(t, "Ben", came.who["name"])

			tc.leave(t, env, member)
			left := owner.hears(t)
			assert.Nil(t, left.who)
			assert.Equal(t, came.id, left.id)
			assert.Greater(t, left.clock, came.clock)
			owner.says(t, clientSays(1, `{}`))
			owner.hearsNothing(t)
		})
	}
}

// A person with no name to show is sent without one, and never as their id or
// address.
func TestPresence_APersonWithoutAName(t *testing.T) {
	env, _, _ := presentEnv(t)
	require.NoError(t, env.srv.AuthStore.CreateUser(t.Context(), &platauth.User{ID: "u-unnamed", Email: "secret.person@example.com"}))
	who := env.srv.presentPerson(t.Context(), "u-unnamed")
	assert.Equal(t, env.srv.personName(t.Context(), "u-unnamed"), who.Name)
	assert.NotContains(t, who.Name, "u-unnamed")
	assert.NotContains(t, who.Name, "@example.com")
}
