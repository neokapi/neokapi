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
	one, two, other := &collabClient{}, &collabClient{}, &collabClient{}
	hub.join("ws1:proj1:file.html:fr", one)
	hub.join("ws1:proj1:file.html:fr", two)
	hub.join("ws1:proj1:file.html:de", other)
	assert.Same(t, one.room, two.room)
	assert.NotSame(t, one.room, other.room)

	hub.removeClient(one)
	assert.Contains(t, hub.rooms, "ws1:proj1:file.html:fr", "somebody is still there")
	hub.removeClient(two)
	assert.NotContains(t, hub.rooms, "ws1:proj1:file.html:fr", "an empty room is removed")
	assert.Contains(t, hub.rooms, "ws1:proj1:file.html:de")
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
