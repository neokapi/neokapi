package client

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// GET /:ws/:id/context/objects/read?names=a,b,c reads several context objects
// in one request. The query names them, joined by commas (no name of the
// layout holds one), and the answer streams them back as frames
// (ContextObjectStreamType), in name order, so a reader holds one object at a
// time and handles them in the order a listing gives.
//
// A frame is a name and its bytes:
//
//	uint32 big-endian  name length, at least 1
//	name
//	uint64 big-endian  data length
//	data
//
// A frame whose name length is 0 ends the stream, and a name the project does
// not hold has no frame. A stream without its end frame was cut short after
// the status was sent.

// ContextObjectStreamType is the media type of the read route's answer.
const ContextObjectStreamType = "application/vnd.kapi.context-objects"

// ContextObjectReadMax is the most names one read may ask for.
const ContextObjectReadMax = 200

// contextObjectReadQuery bounds the names one read carries, in bytes of its
// query, well under the request-line limits of the proxies in front of a
// server.
const contextObjectReadQuery = 6 << 10

// WriteContextObjectFrame writes one object of a read's answer.
func WriteContextObjectFrame(w io.Writer, name string, data []byte) error {
	if name == "" {
		return errors.New("a context object frame needs a name")
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(name)))
	if _, err := w.Write(head[:]); err != nil {
		return err
	}
	if _, err := io.WriteString(w, name); err != nil {
		return err
	}
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(data)))
	if _, err := w.Write(size[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

// WriteContextObjectEnd writes the frame that ends a read's answer.
func WriteContextObjectEnd(w io.Writer) error {
	_, err := w.Write([]byte{0, 0, 0, 0})
	return err
}

// maxFrameName bounds a frame's name, far above any name of the layout.
const maxFrameName = 4096

// ReadContextObjectFrames reads a read's answer, handing each object to fn in
// the order the frames arrive. An object over limit bytes, a frame that is
// cut short and an answer with no end frame are errors, as is an error from
// fn, which stops the read.
func ReadContextObjectFrames(r io.Reader, limit int64, fn func(name string, data []byte) error) error {
	br := bufio.NewReader(r)
	for {
		var head [4]byte
		if _, err := io.ReadFull(br, head[:]); err != nil {
			return fmt.Errorf("context objects: the answer ended before its end frame: %w", err)
		}
		n := binary.BigEndian.Uint32(head[:])
		if n == 0 {
			return nil
		}
		if n > maxFrameName {
			return fmt.Errorf("context objects: a frame names %d bytes, more than any name", n)
		}
		name := make([]byte, n)
		if _, err := io.ReadFull(br, name); err != nil {
			return fmt.Errorf("context objects: a frame was cut short: %w", err)
		}
		var size [8]byte
		if _, err := io.ReadFull(br, size[:]); err != nil {
			return fmt.Errorf("context objects: frame %s was cut short: %w", name, err)
		}
		m := binary.BigEndian.Uint64(size[:])
		if m > uint64(limit) {
			return fmt.Errorf("context objects: %s holds %d bytes, over the %d an object may", name, m, limit)
		}
		data := make([]byte, m)
		if _, err := io.ReadFull(br, data); err != nil {
			return fmt.Errorf("context objects: frame %s was cut short: %w", name, err)
		}
		if err := fn(string(name), data); err != nil {
			return err
		}
	}
}

// ErrNoContextObjectRead is the answer of a server that has no read route,
// one older than it. The caller reads the objects one at a time instead.
var ErrNoContextObjectRead = errors.New("context objects: the server reads one object at a time")

// ReadContextObjects reads the named objects, as many in one request as
// ContextObjectReadMax and the length of a query allow, handing each to fn in
// name order. Names the project does not hold are passed over; the caller
// compares what arrived with what it asked for. A server with no read route
// answers ErrNoContextObjectRead.
func (c *BowrainClient) ReadContextObjects(ctx context.Context, names []string, limit int64, fn func(name string, data []byte) error) error {
	base, err := c.contextObjectsPath()
	if err != nil {
		return err
	}
	for _, batch := range readBatches(slices.Sorted(slices.Values(names))) {
		target := base + "/read?names=" + url.QueryEscape(strings.Join(batch, ","))
		if err := c.readContextObjects(ctx, target, limit, fn); err != nil {
			return err
		}
	}
	return nil
}

// readBatches splits names into the reads that carry them: at most
// ContextObjectReadMax names, and at most contextObjectReadQuery bytes of
// them, in each.
func readBatches(names []string) [][]string {
	var out [][]string
	start, size := 0, 0
	for i, name := range names {
		if i > start && (i-start == ContextObjectReadMax || size+len(name)+1 > contextObjectReadQuery) {
			out = append(out, names[start:i])
			start, size = i, 0
		}
		size += len(name) + 1
	}
	if start < len(names) {
		out = append(out, names[start:])
	}
	return out
}

func (c *BowrainClient) readContextObjects(ctx context.Context, target string, limit int64, fn func(string, []byte) error) error {
	resp, err := c.contextObjectsDo(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	switch {
	case resp.StatusCode == http.StatusOK && strings.TrimSpace(mediaType) == ContextObjectStreamType:
		return ReadContextObjectFrames(resp.Body, limit, fn)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		if e := contextObjectRefusal(resp); e.Code == ContextObjectNoProjectCode {
			return e
		}
		return ErrNoContextObjectRead
	case resp.StatusCode == http.StatusOK:
		// Any other 200 is not this route answering: a server older than
		// it, behind something that answers unknown paths.
		return ErrNoContextObjectRead
	}
	e := contextObjectRefusal(resp)
	if e.StatusCode == http.StatusBadRequest && e.Code == ContextObjectInvalidCode && e.Details == "read" {
		// A server older than the route reads "read" as an object's name.
		return ErrNoContextObjectRead
	}
	return e
}
