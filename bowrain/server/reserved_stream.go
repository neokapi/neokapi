package server

import (
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// refuseReservedStream refuses a request that names the reserved stream value
// in its path or its query, whatever the parameter is called, so every route
// refuses it the same way.
func refuseReservedStream() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			for _, p := range c.PathValues() {
				if store.ReservedStream(unescapeParam(p.Value)) {
					return apiErr(c, http.StatusBadRequest, store.ErrReservedStream.Error())
				}
			}
			for _, values := range c.QueryParams() {
				if slices.ContainsFunc(values, store.ReservedStream) {
					return apiErr(c, http.StatusBadRequest, store.ErrReservedStream.Error())
				}
			}
			return next(c)
		}
	}
}

// streamBinder binds a request as Echo does and refuses a body that names the
// reserved stream value. The handler answers the error as any other request it
// cannot read.
type streamBinder struct{ echo.DefaultBinder }

func (b *streamBinder) Bind(c *echo.Context, target any) error {
	if err := b.DefaultBinder.Bind(c, target); err != nil {
		return err
	}
	if namesReservedStream(reflect.ValueOf(target)) {
		return store.ErrReservedStream
	}
	return nil
}

// streamFields are the body fields that name a stream, by their JSON name.
var streamFields = map[string]bool{
	"stream": true, "stream_name": true, "default_stream": true,
	"parent": true, "parent_name": true,
}

// namesReservedStream reports whether a bound request body names the reserved
// stream value in one of its own fields or in those of a struct it embeds.
func namesReservedStream(v reflect.Value) bool {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return false
	}
	for field, value := range v.Fields() {
		if field.Anonymous {
			if namesReservedStream(value) {
				return true
			}
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !streamFields[name] {
			continue
		}
		for value.Kind() == reflect.Pointer && !value.IsNil() {
			value = value.Elem()
		}
		if value.Kind() == reflect.String && store.ReservedStream(value.String()) {
			return true
		}
	}
	return false
}
