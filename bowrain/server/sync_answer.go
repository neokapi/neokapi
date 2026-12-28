package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/storage/compression"
)

// syncCompressorPool is the zstd compression pool of the sync answers.
var syncCompressorPool = compression.NewPool(nil)

// writeSyncJSON answers with v as JSON, compressed where the request accepts it:
// with zstd if the request lists it, else with gzip. kapi lists zstd for a pull.
// For a tree it lists nothing, so Go's transport asks for gzip and unpacks it.
//
// The body is complete before the first byte is sent, and the header has its
// length. A failure is therefore an error status, and an answer that is cut
// short is an error for the client.
func writeSyncJSON(c *echo.Context, v any) error {
	body, err := answerStep(c, "encode", func() ([]byte, error) { return json.Marshal(v) })
	if err != nil {
		return serverErr(c, fmt.Errorf("marshal the sync answer: %w", err))
	}
	header := c.Response().Header()
	header.Add(echo.HeaderVary, echo.HeaderAcceptEncoding)
	accepted := c.Request().Header.Values(echo.HeaderAcceptEncoding)
	encoding, compress := "", syncCompressorPool.Compress
	switch {
	case acceptsEncoding(accepted, "zstd"):
		encoding = "zstd"
	case acceptsEncoding(accepted, "gzip"):
		encoding, compress = "gzip", gzipHashes
	}
	if encoding != "" {
		if body, err = answerStep(c, "compress", func() ([]byte, error) { return compress(body) }); err != nil {
			return serverErr(c, err)
		}
		header.Set(echo.HeaderContentEncoding, encoding)
	}
	header.Set(echo.HeaderContentLength, strconv.Itoa(len(body)))
	_, err = answerStep(c, "send", func() ([]byte, error) { return body, c.JSONBlob(http.StatusOK, body) })
	return err
}

// answerStep traces one step of a sync answer and the size of what it made. The
// time to send an answer includes the time the client takes to read it.
func answerStep(c *echo.Context, step string, do func() ([]byte, error)) ([]byte, error) {
	_, span := coreobserve.Start(c.Request().Context(), "sync.answer", "sync answer: "+step)
	body, err := do()
	span.SetAttr("bytes", strconv.Itoa(len(body)))
	span.End(err)
	return body, err
}

// gzipHashes compresses an answer that is mostly hashes in hexadecimal digits,
// as a tree is. Hashes have no repeats to search for, and a digit has 4 bits of
// information in its 8, so Huffman coding alone halves the answer in the least
// time.
func gzipHashes(data []byte) ([]byte, error) {
	buf := bytes.NewBuffer(make([]byte, 0, len(data)*9/16+512))
	w, err := gzip.NewWriterLevel(buf, gzip.HuffmanOnly)
	if err != nil {
		return nil, fmt.Errorf("gzip the sync answer: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return nil, fmt.Errorf("gzip the sync answer: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("gzip the sync answer: %w", err)
	}
	return buf.Bytes(), nil
}

// acceptsEncoding reports whether the Accept-Encoding headers list name with a
// weight above zero. A wildcard counts for nothing: the plain answer is always
// acceptable there.
func acceptsEncoding(headers []string, name string) bool {
	for _, header := range headers {
		for entry := range strings.SplitSeq(header, ",") {
			coding, parameter, _ := strings.Cut(entry, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), name) {
				continue
			}
			key, weight, _ := strings.Cut(parameter, "=")
			if !strings.EqualFold(strings.TrimSpace(key), "q") {
				return true
			}
			q, err := strconv.ParseFloat(strings.TrimSpace(weight), 64)
			return err == nil && q > 0
		}
	}
	return false
}
