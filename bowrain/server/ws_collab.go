package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// collabRoomKey names a room: one document of one stream, in one language.
type collabRoomKey struct {
	project, stream, item, locale string
}

// LogValue names the room in a log line.
func (k collabRoomKey) LogValue() slog.Value {
	return slog.GroupValue(slog.String("project", k.project), slog.String("stream", k.stream),
		slog.String("item", k.item), slog.String("locale", k.locale))
}

// collabRoom holds the people who have one document open in one language.
type collabRoom struct {
	key collabRoomKey

	mu      sync.RWMutex
	clients map[*collabClient]struct{}
}

// collabClient is one connection to a room. The server decides who is on it;
// from the client it takes the block that is selected.
type collabClient struct {
	conn *websocket.Conn
	room *collabRoom
	id   uint64

	// The room's lock guards the rest.

	who presentPerson
	// clock counts what the others were told about this connection.
	clock uint64
	// shown says that the others see this person.
	shown bool
}

// collabHub manages all active rooms and clients.
type collabHub struct {
	mu    sync.RWMutex
	rooms map[collabRoomKey]*collabRoom
}

func newCollabHub() *collabHub {
	return &collabHub{
		rooms: make(map[collabRoomKey]*collabRoom),
	}
}

// join adds a client to the room of key, and tells the client who is there.
func (h *collabHub) join(key collabRoomKey, client *collabClient) {
	h.mu.Lock()
	room, ok := h.rooms[key]
	if !ok {
		room = &collabRoom{key: key, clients: make(map[*collabClient]struct{})}
		h.rooms[key] = room
	}
	client.room = room
	room.mu.Lock()
	var there [][]byte
	for other := range room.clients {
		if other.shown {
			there = append(there, presenceMessage(other.id, other.clock, &other.who))
		}
	}
	room.clients[client] = struct{}{}
	room.mu.Unlock()
	h.mu.Unlock()

	for _, msg := range there {
		client.send(msg)
	}
}

// removeClient removes a client from its room, tells the others that the person
// has left, and cleans up empty rooms.
func (h *collabHub) removeClient(client *collabClient) {
	room := client.room
	room.report(client, presenceReport{away: true})
	h.mu.Lock()
	defer h.mu.Unlock()
	room.mu.Lock()
	defer room.mu.Unlock()
	delete(room.clients, client)
	if len(room.clients) == 0 {
		delete(h.rooms, room.key)
	}
}

// report takes what a client says about itself, and tells the others in the
// room. A client repeats its report every 15 seconds and the others drop a
// person they have not heard of for 30, so a report without news is passed on
// too.
func (room *collabRoom) report(client *collabClient, says presenceReport) {
	room.mu.Lock()
	if says.away && !client.shown {
		room.mu.Unlock()
		return
	}
	client.shown = !says.away
	client.who.SelectedBlock = says.block
	client.clock++
	var who *presentPerson
	if client.shown {
		who = &client.who
	}
	msg := presenceMessage(client.id, client.clock, who)
	others := make([]*collabClient, 0, len(room.clients))
	for other := range room.clients {
		if other != client {
			others = append(others, other)
		}
	}
	room.mu.Unlock()

	for _, other := range others {
		other.send(msg)
	}
}

// send writes a message to the client. The connection may be another person's
// than the request being served, so the write has a timeout of its own.
func (c *collabClient) send(msg []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageBinary, msg); err != nil {
		slog.Info("collab: failed to write to client", "id", c.who.UserID, "error", err)
	}
}

// presentPerson is who the others in a room see for userID.
func (s *Server) presentPerson(ctx context.Context, userID string) presentPerson {
	who := presentPerson{UserID: userID, Name: s.personName(ctx, userID)}
	if s.AuthStore == nil {
		return who
	}
	if u, err := s.AuthStore.GetUser(ctx, userID); err == nil && u != nil && len(u.AvatarURL) <= presenceMaxAvatar {
		who.AvatarURL = u.AvatarURL
	}
	return who
}

// selectedBlocks checks the blocks one client selects, one lookup for each
// change of the selection.
type selectedBlocks struct {
	s               *Server
	key             collabRoomKey
	asked, answered string
}

// in returns blockID when it is a block of the document, and "" otherwise.
func (b *selectedBlocks) in(ctx context.Context, blockID string) string {
	if blockID == b.asked {
		return b.answered
	}
	if b.s.ContentStore == nil {
		return ""
	}
	sb, err := b.s.ContentStore.GetBlock(ctx, b.key.project, b.key.stream, blockID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		// Not remembered: the client reports the block again.
		slog.WarnContext(ctx, "collab: the selected block could not be read", "project", b.key.project, "error", err)
		return ""
	}
	b.asked, b.answered = blockID, ""
	if err == nil && sb.ItemName == b.key.item {
		b.answered = blockID
	}
	return b.answered
}

// HandleCollabWebSocket is the presence socket of a document: it tells the
// people who have the document open about each other. The server says who a
// person is, and takes from the client the block that is selected.
// Route: GET /api/v1/:ws/:id/collab/:ref
// Query params: item and locale (required)
func (s *Server) HandleCollabWebSocket(c *echo.Context) error {
	key := collabRoomKey{
		project: projectParam(c),
		stream:  bstore.RunStream(streamParam(c)),
		item:    fileParam(c),
		locale:  c.QueryParam("locale"),
	}
	if key.locale == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "locale query param required")
	}

	userID := getUserID(c)
	if userID == "" {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}

	// Upgrade to WebSocket.
	conn, err := websocket.Accept(upgradeWriter(c), c.Request(), &websocket.AcceptOptions{
		Subprotocols:   []string{"yjs"},
		OriginPatterns: s.wsOriginPatterns(c),
	})
	if err != nil {
		return fmt.Errorf("collab: websocket accept: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()

	conn.SetReadLimit(presenceMaxBytes)

	ctx := c.Request().Context()
	client := &collabClient{conn: conn, id: newPresenceID(), who: s.presentPerson(ctx, userID)}
	s.collabHub.join(key, client)

	slog.Info("collab: user joined room", "user_id", userID, "room", key)

	defer func() {
		s.collabHub.removeClient(client)
		slog.Info("collab: user left room", "user_id", userID, "room", key)
	}()

	held, release := s.holdRequest(c, key.project, principal.Need{Permission: platauth.PermViewContent})
	defer release()
	closeWithHeld(held, conn)

	var reader presenceReader
	blocks := selectedBlocks{s: s, key: key}
	for {
		msgType, msg, err := conn.Read(ctx)
		if err != nil {
			// Normal close or context canceled.
			return nil
		}
		if held.Err() != nil {
			continue // the socket is closing: nothing more is passed on
		}
		if msgType != websocket.MessageBinary {
			continue
		}
		says, ok := reader.read(msg)
		if !ok {
			continue
		}
		says.block = blocks.in(ctx, says.block)
		client.room.report(client, says)
		client.send(presenceHeard())
	}
}

// getUserID extracts the user ID from the Echo context (set by AuthMiddleware).
func getUserID(c *echo.Context) string {
	if v := c.Get("user_id"); v != nil {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}
