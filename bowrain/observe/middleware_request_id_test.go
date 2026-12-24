package observe

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

func TestRequestIDMiddleware_TakesAnIDOfItsOwnForm(t *testing.T) {
	var got string
	e := echo.New()
	e.Use(RequestIDMiddleware())
	e.GET("/", func(c *echo.Context) error {
		got, _ = c.Get("request_id").(string)
		return c.NoContent(http.StatusNoContent)
	})
	for name, tc := range map[string]struct {
		sent string
		kept bool
	}{
		"a page's":        {"0f8fad5bd9cb469fa16570867728950e", true},
		"a UUID":          {"0f8fad5b-d9cb-469f-a165-70867728950e", true},
		"dots":            {"kapi.push_12-A", true},
		"the longest":     {strings.Repeat("a", 64), true},
		"none":            {"", false},
		"too long":        {strings.Repeat("a", 65), false},
		"a space":         {"two words", false},
		"markup":          {"<b>bold</b>", false},
		"another letter":  {"é", false},
		"a line break":    {"a\nlevel=ERROR", false},
		"a quote":         {`a"b`, false},
		"only separators": {"---", true},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set(RequestIDHeader, tc.sent)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			assert.NotEmpty(t, got)
			assert.Equal(t, got, rec.Header().Get(RequestIDHeader))
			assert.Equal(t, tc.kept, got == tc.sent)
		})
	}
}
