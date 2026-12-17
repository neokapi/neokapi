package protocol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// ErrNoBlob is returned by a BlobStore for a handle it does not hold.
var ErrNoBlob = errors.New("function: no such blob")

// BlobStore holds the bytes behind blob handles. The host hands the guest
// handles and never the store's own addresses or credentials; where the
// bytes live is the store's concern.
type BlobStore interface {
	// Stat describes a blob.
	Stat(ctx context.Context, handle string) (*functionv1.Blob, error)
	// ReadAt reads into p from offset off, with io.ReaderAt semantics: fewer
	// bytes than len(p) come with an error, io.EOF at the end.
	ReadAt(ctx context.Context, handle string, p []byte, off int64) (int, error)
	// Create starts an empty blob for writing and returns its handle.
	Create(ctx context.Context, mediaType string) (string, error)
	// Append adds bytes to a blob that has not been committed.
	Append(ctx context.Context, handle string, p []byte) error
	// Commit finishes a blob; it can no longer be written.
	Commit(ctx context.Context, handle string) (*functionv1.Blob, error)
}

// MemoryBlobs is a BlobStore in memory, for tests and local runs.
type MemoryBlobs struct {
	mu    sync.Mutex
	blobs map[string]*memBlob
	next  int
}

type memBlob struct {
	mediaType string
	data      []byte
	committed bool
}

// NewMemoryBlobs returns an empty in-memory store.
func NewMemoryBlobs() *MemoryBlobs { return &MemoryBlobs{blobs: map[string]*memBlob{}} }

// Put stores data as a committed blob and returns its handle, for giving a
// function an input.
func (m *MemoryBlobs) Put(mediaType string, data []byte) *functionv1.Blob {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.newHandle()
	m.blobs[h] = &memBlob{mediaType: mediaType, data: append([]byte(nil), data...), committed: true}
	return &functionv1.Blob{Handle: h, MediaType: mediaType, Size: int64(len(data))}
}

// Bytes returns a copy of a blob's bytes.
func (m *MemoryBlobs) Bytes(handle string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.blobs[handle]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), b.data...), true
}

func (m *MemoryBlobs) newHandle() string {
	m.next++
	return "mem-" + strconv.Itoa(m.next)
}

func (m *MemoryBlobs) get(handle string) (*memBlob, error) {
	b, ok := m.blobs[handle]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoBlob, handle)
	}
	return b, nil
}

// Stat implements BlobStore.
func (m *MemoryBlobs) Stat(_ context.Context, handle string) (*functionv1.Blob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.get(handle)
	if err != nil {
		return nil, err
	}
	return &functionv1.Blob{Handle: handle, MediaType: b.mediaType, Size: int64(len(b.data))}, nil
}

// ReadAt implements BlobStore.
func (m *MemoryBlobs) ReadAt(_ context.Context, handle string, p []byte, off int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.get(handle)
	if err != nil {
		return 0, err
	}
	if off < 0 {
		return 0, fmt.Errorf("function: negative offset %d", off)
	}
	if off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Create implements BlobStore.
func (m *MemoryBlobs) Create(_ context.Context, mediaType string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.newHandle()
	m.blobs[h] = &memBlob{mediaType: mediaType}
	return h, nil
}

// Append implements BlobStore.
func (m *MemoryBlobs) Append(_ context.Context, handle string, p []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.get(handle)
	if err != nil {
		return err
	}
	if b.committed {
		return fmt.Errorf("function: blob %q is committed", handle)
	}
	b.data = append(b.data, p...)
	return nil
}

// Commit implements BlobStore.
func (m *MemoryBlobs) Commit(_ context.Context, handle string) (*functionv1.Blob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.get(handle)
	if err != nil {
		return nil, err
	}
	b.committed = true
	return &functionv1.Blob{Handle: handle, MediaType: b.mediaType, Size: int64(len(b.data))}, nil
}

// ─────────────────────────────────────────────────────────────────────────
// Blob host calls
// ─────────────────────────────────────────────────────────────────────────

// A guest may read only the blobs named in its request and those it created
// and closed, and write only those it created and has not closed. A handle
// outside those sets is refused with a reply error, as an unknown handle is:
// the guest learns nothing about blobs that are not its own.

func (s *Session) blobRead(ctx context.Context, r *functionv1.BlobRead) (*functionv1.HostReply, error) {
	if s.cfg.Blobs == nil || !s.readable[r.GetHandle()] {
		return refuse("no readable blob %q", r.GetHandle()), nil
	}
	if r.GetOffset() < 0 || r.GetLength() < 0 {
		return refuse("negative offset or length"), nil
	}
	n := min(int(r.GetLength()), s.limits.ChunkBytes)
	buf := make([]byte, n)
	got, err := s.cfg.Blobs.ReadAt(ctx, r.GetHandle(), buf, r.GetOffset())
	eof := errors.Is(err, io.EOF)
	if err != nil && !eof {
		return nil, fmt.Errorf("function: read blob: %w", err)
	}
	return &functionv1.HostReply{Reply: &functionv1.HostReply_Data{Data: &functionv1.BlobData{Data: buf[:got], Eof: eof}}}, nil
}

func (s *Session) blobCreate(ctx context.Context, c *functionv1.BlobCreate) (*functionv1.HostReply, error) {
	if s.cfg.Blobs == nil {
		return refuse("this host holds no blobs"), nil
	}
	s.created++
	if s.created > s.limits.MaxBlobs {
		return nil, fmt.Errorf("%w: more than %d blobs created", ErrBlobLimit, s.limits.MaxBlobs)
	}
	h, err := s.cfg.Blobs.Create(ctx, c.GetMediaType())
	if err != nil {
		return nil, fmt.Errorf("function: create blob: %w", err)
	}
	s.writable[h] = true
	return &functionv1.HostReply{Reply: &functionv1.HostReply_Blob{Blob: &functionv1.Blob{Handle: h, MediaType: c.GetMediaType()}}}, nil
}

func (s *Session) blobWrite(ctx context.Context, w *functionv1.BlobWrite) (*functionv1.HostReply, error) {
	if !s.writable[w.GetHandle()] {
		return refuse("no writable blob %q", w.GetHandle()), nil
	}
	s.written += int64(len(w.GetData()))
	if s.written > s.limits.MaxBlobBytes {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrBlobLimit, s.limits.MaxBlobBytes)
	}
	if err := s.cfg.Blobs.Append(ctx, w.GetHandle(), w.GetData()); err != nil {
		return nil, fmt.Errorf("function: write blob: %w", err)
	}
	return &functionv1.HostReply{}, nil
}

func (s *Session) blobClose(ctx context.Context, c *functionv1.BlobClose) (*functionv1.HostReply, error) {
	if !s.writable[c.GetHandle()] {
		return refuse("no writable blob %q", c.GetHandle()), nil
	}
	b, err := s.cfg.Blobs.Commit(ctx, c.GetHandle())
	if err != nil {
		return nil, fmt.Errorf("function: close blob: %w", err)
	}
	delete(s.writable, c.GetHandle())
	s.readable[c.GetHandle()] = true
	return &functionv1.HostReply{Reply: &functionv1.HostReply_Blob{Blob: b}}, nil
}

func (s *Session) emitBlob(ctx context.Context, e *functionv1.EmitBlob) (*functionv1.HostReply, error) {
	if s.writable[e.GetHandle()] {
		return refuse("blob %q is still open; close it first", e.GetHandle()), nil
	}
	if !s.readable[e.GetHandle()] {
		return refuse("no blob %q", e.GetHandle()), nil
	}
	b, err := s.cfg.Blobs.Stat(ctx, e.GetHandle())
	if err != nil {
		return nil, fmt.Errorf("function: emit blob: %w", err)
	}
	if _, seen := s.Emitted[e.GetName()]; !seen && len(s.Emitted) >= s.limits.MaxBlobs {
		return nil, fmt.Errorf("%w: more than %d blobs emitted", ErrBlobLimit, s.limits.MaxBlobs)
	}
	s.Emitted[e.GetName()] = b
	return &functionv1.HostReply{}, nil
}
