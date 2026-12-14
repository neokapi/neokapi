package sdk

import (
	"errors"
	"io"

	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// chunkBytes is the most one blob read or write moves across the import.
const chunkBytes = 64 << 10

// Input opens the blob the request names under name, for reading.
func (c *Context) Input(name string) (*BlobReader, bool) {
	b, ok := c.inputs[name]
	if !ok {
		return nil, false
	}
	return &BlobReader{h: c.h, blob: b}, true
}

// BlobReader reads a blob in chunks through the host. It implements
// io.Reader.
type BlobReader struct {
	h    host
	blob *functionv1.Blob
	off  int64
	eof  bool
}

// Blob describes the blob being read.
func (r *BlobReader) Blob() *functionv1.Blob { return r.blob }

func (r *BlobReader) Read(p []byte) (int, error) {
	if r.eof {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	reply, err := r.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_BlobRead{BlobRead: &functionv1.BlobRead{
		Handle: r.blob.GetHandle(),
		Offset: r.off,
		Length: int32(min(len(p), chunkBytes)),
	}}})
	if err != nil {
		return 0, err
	}
	n := copy(p, reply.GetData().GetData())
	r.off += int64(n)
	if reply.GetData().GetEof() {
		r.eof = true
		if n == 0 {
			return 0, io.EOF
		}
	}
	return n, nil
}

// CreateBlob starts a new blob for writing.
func (c *Context) CreateBlob(mediaType string) (*BlobWriter, error) {
	reply, err := c.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_BlobCreate{BlobCreate: &functionv1.BlobCreate{MediaType: mediaType}}})
	if err != nil {
		return nil, err
	}
	return &BlobWriter{h: c.h, blob: reply.GetBlob()}, nil
}

// BlobWriter writes a blob in chunks through the host. It implements
// io.WriteCloser; Close finishes the blob.
type BlobWriter struct {
	h      host
	blob   *functionv1.Blob
	closed bool
}

func (w *BlobWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("sdk: write to a closed blob")
	}
	written := 0
	for len(p) > 0 {
		n := min(len(p), chunkBytes)
		if _, err := w.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_BlobWrite{BlobWrite: &functionv1.BlobWrite{
			Handle: w.blob.GetHandle(),
			Data:   p[:n],
		}}}); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// Close finishes the blob. Its final description is available from Blob.
func (w *BlobWriter) Close() error {
	if w.closed {
		return nil
	}
	reply, err := w.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_BlobClose{BlobClose: &functionv1.BlobClose{Handle: w.blob.GetHandle()}}})
	if err != nil {
		return err
	}
	w.blob, w.closed = reply.GetBlob(), true
	return nil
}

// Blob describes the blob being written.
func (w *BlobWriter) Blob() *functionv1.Blob { return w.blob }

// EmitBlob hands a closed blob back as the invocation's output under name.
func (c *Context) EmitBlob(name string, w *BlobWriter) error {
	_, err := c.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_EmitBlob{EmitBlob: &functionv1.EmitBlob{
		Name:   name,
		Handle: w.blob.GetHandle(),
	}}})
	return err
}
