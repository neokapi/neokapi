package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollabHub_ARoomPerDocumentAndLanguage(t *testing.T) {
	hub := newCollabHub()
	key := collabRoomKey{project: "proj1", stream: "main", item: "a:b", locale: "fr"}
	one, two := &collabClient{}, &collabClient{}
	hub.join(key, one)
	hub.join(key, two)
	assert.Same(t, one.room, two.room)
	for _, other := range []collabRoomKey{
		{project: "proj1", stream: "main", item: "a:b", locale: "de"},
		{project: "proj1", stream: "feature", item: "a:b", locale: "fr"},
		{project: "proj1", stream: "main", item: "a", locale: "b:fr"},
		{project: "proj2", stream: "main", item: "a:b", locale: "fr"},
	} {
		client := &collabClient{}
		hub.join(other, client)
		assert.NotSame(t, one.room, client.room, "%+v", other)
		hub.removeClient(client)
		assert.NotContains(t, hub.rooms, other)
	}

	hub.removeClient(one)
	assert.Contains(t, hub.rooms, key, "somebody is still there")
	hub.removeClient(two)
	assert.Empty(t, hub.rooms, "an empty room is removed")
}

func TestCollabWebSocket_RequiresLocale(t *testing.T) {
	s := &Server{collabHub: newCollabHub()}
	e := echo.New()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ws1/p1/collab/main?item=file.html", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws1"}, {Name: "pid", Value: "p1"}})

	err := s.HandleCollabWebSocket(c)
	require.Error(t, err)
	var he *echo.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusBadRequest, he.Code)
}

func TestCollabWebSocket_RequiresAuth(t *testing.T) {
	s := &Server{collabHub: newCollabHub()}
	e := echo.New()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ws1/p1/collab/main?item=file.html&locale=fr", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws1"}, {Name: "pid", Value: "p1"}})

	err := s.HandleCollabWebSocket(c)
	require.Error(t, err)
	var he *echo.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusUnauthorized, he.Code)
}
