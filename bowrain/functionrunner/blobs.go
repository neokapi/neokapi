package functionrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
	"github.com/neokapi/neokapi/core/function/protocol"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// errBlobTransfer marks a failure to move blob bytes to or from a presigned
// URL, so the response can say STATUS_BLOB_TRANSFER rather than a trap.
var errBlobTransfer = errors.New("function runner: blob transfer failed")

// URLPolicy says which presigned URLs the runner will request: https only,
// to a listed host, at an address outside loopback, link-local and the
// private ranges. The URL is checked before any request, and the address
// again when each connection is dialled.
type URLPolicy struct {
	// Hosts lists the hosts a URL may name: in production, the exchange
	// bucket's host. Required outside Local mode; in Local mode an empty
	// list admits any host.
	Hosts []string
	// AllowAddrs admits addresses in these prefixes that would otherwise be
	// refused, such as a private S3 endpoint. Empty in production.
	AllowAddrs []netip.Prefix

	local bool // set from Options.Local
}

// dialAllowed checks the address a blob connection is about to reach.
func (p URLPolicy) dialAllowed(address string) error {
	if p.local {
		return nil
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("function runner: refused address %q: %w", address, err)
	}
	a := ap.Addr().Unmap()
	for _, pre := range p.AllowAddrs {
		if pre.Contains(a) {
			return nil
		}
	}
	if !publicAddr(a) {
		return fmt.Errorf("function runner: refused address %s: not a public address", a)
	}
	return nil
}

// sharedAddrSpace is 100.64.0.0/10, carrier-grade NAT, which netip does not
// count as private.
var sharedAddrSpace = netip.MustParsePrefix("100.64.0.0/10")

func publicAddr(a netip.Addr) bool {
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() &&
		!a.IsLinkLocalUnicast() && !sharedAddrSpace.Contains(a)
}

func (p URLPolicy) check(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("unreadable URL: %w", err)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !p.local {
			return errors.New("URL is not https")
		}
	default:
		return fmt.Errorf("URL scheme %q is not allowed", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URL carries user information")
	}
	if u.Hostname() == "" {
		return errors.New("URL names no host")
	}
	if len(p.Hosts) > 0 {
		host := strings.ToLower(u.Hostname())
		for _, h := range p.Hosts {
			if host == strings.ToLower(h) {
				return nil
			}
		}
		return fmt.Errorf("host %q is not allowed", u.Hostname())
	}
	return nil
}

// presignedBlobs is the BlobStore of one invocation. Inputs are read from
// presigned GET URLs with range requests; blobs the function creates are held
// in memory (the runner has no writable disk) and uploaded to a presigned PUT
// when the function emits them. The function sees only the handles.
type presignedBlobs struct {
	http *http.Client

	mu      sync.Mutex
	inputs  map[string]*runnerv1.InputBlob
	created map[string]*memOut
	next    int
}

type memOut struct {
	mediaType string
	data      bytes.Buffer
	committed bool
}

func newPresignedBlobs(client *http.Client) *presignedBlobs {
	return &presignedBlobs{http: client, inputs: map[string]*runnerv1.InputBlob{}, created: map[string]*memOut{}}
}

// addInput registers an input and returns the handle the function gets.
func (s *presignedBlobs) addInput(in *runnerv1.InputBlob) *functionv1.Blob {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	h := "in-" + strconv.Itoa(s.next)
	s.inputs[h] = in
	return &functionv1.Blob{Handle: h, MediaType: in.GetMediaType(), Size: in.GetSize()}
}

// Stat implements protocol.BlobStore.
func (s *presignedBlobs) Stat(_ context.Context, handle string) (*functionv1.Blob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in, ok := s.inputs[handle]; ok {
		return &functionv1.Blob{Handle: handle, MediaType: in.GetMediaType(), Size: in.GetSize()}, nil
	}
	if b, ok := s.created[handle]; ok {
		return &functionv1.Blob{Handle: handle, MediaType: b.mediaType, Size: int64(b.data.Len())}, nil
	}
	return nil, fmt.Errorf("%w: %q", protocol.ErrNoBlob, handle)
}

// ReadAt implements protocol.BlobStore.
func (s *presignedBlobs) ReadAt(ctx context.Context, handle string, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("function runner: negative offset %d", off)
	}
	s.mu.Lock()
	in, isInput := s.inputs[handle]
	out, isCreated := s.created[handle]
	var held []byte
	if isCreated {
		held = out.data.Bytes()
	}
	s.mu.Unlock()

	switch {
	case isCreated:
		if off >= int64(len(held)) {
			return 0, io.EOF
		}
		n := copy(p, held[off:])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	case isInput:
		return s.readRange(ctx, in, p, off)
	}
	return 0, fmt.Errorf("%w: %q", protocol.ErrNoBlob, handle)
}

// readRange reads len(p) bytes at off from an input's presigned GET.
func (s *presignedBlobs) readRange(ctx context.Context, in *runnerv1.InputBlob, p []byte, off int64) (int, error) {
	size := in.GetSize()
	if off >= size {
		return 0, io.EOF
	}
	want := min(int64(len(p)), size-off)
	if want == 0 {
		return 0, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.GetGetUrl(), nil)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errBlobTransfer, err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+want-1))
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: GET input: %w", errBlobTransfer, redact(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		// A store that ignores Range sends the whole object.
		if _, err := io.CopyN(io.Discard, resp.Body, off); err != nil {
			return 0, fmt.Errorf("%w: GET input: %w", errBlobTransfer, err)
		}
	default:
		return 0, fmt.Errorf("%w: GET input answered %s", errBlobTransfer, resp.Status)
	}
	n, err := io.ReadFull(resp.Body, p[:want])
	if err != nil {
		return n, fmt.Errorf("%w: GET input: read %d of %d bytes: %w", errBlobTransfer, n, want, err)
	}
	if int64(n) < int64(len(p)) {
		return n, io.EOF
	}
	return n, nil
}

// Create implements protocol.BlobStore.
func (s *presignedBlobs) Create(_ context.Context, mediaType string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	h := "out-" + strconv.Itoa(s.next)
	s.created[h] = &memOut{mediaType: mediaType}
	return h, nil
}

// Append implements protocol.BlobStore. The session caps the bytes a
// function may write, so the buffers stay within that cap.
func (s *presignedBlobs) Append(_ context.Context, handle string, p []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.created[handle]
	if !ok {
		return fmt.Errorf("%w: %q", protocol.ErrNoBlob, handle)
	}
	if b.committed {
		return fmt.Errorf("function runner: blob %q is committed", handle)
	}
	b.data.Write(p)
	return nil
}

// Commit implements protocol.BlobStore.
func (s *presignedBlobs) Commit(_ context.Context, handle string) (*functionv1.Blob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.created[handle]
	if !ok {
		return nil, fmt.Errorf("%w: %q", protocol.ErrNoBlob, handle)
	}
	b.committed = true
	return &functionv1.Blob{Handle: handle, MediaType: b.mediaType, Size: int64(b.data.Len())}, nil
}

// upload PUTs a created blob to a presigned URL.
func (s *presignedBlobs) upload(ctx context.Context, handle, putURL string) error {
	s.mu.Lock()
	b, ok := s.created[handle]
	var body []byte
	var mediaType string
	if ok {
		body, mediaType = b.data.Bytes(), b.mediaType
	}
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %q", protocol.ErrNoBlob, handle)
	}
	return putBytes(ctx, s.http, putURL, body, mediaType)
}

// putBytes PUTs body to a presigned URL.
func putBytes(ctx context.Context, client *http.Client, putURL string, body []byte, mediaType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %w", errBlobTransfer, redact(err))
	}
	req.ContentLength = int64(len(body))
	if mediaType != "" {
		req.Header.Set("Content-Type", mediaType)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: PUT output: %w", errBlobTransfer, redact(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%w: PUT output answered %s", errBlobTransfer, resp.Status)
	}
	return nil
}

// fetchModule GETs module bytes from a presigned URL, refusing more than
// maxBytes.
func fetchModule(ctx context.Context, client *http.Client, getURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, getURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: module: %w", errBlobTransfer, redact(err))
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: GET module: %w", errBlobTransfer, redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: GET module answered %s", errBlobTransfer, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read module: %w", errBlobTransfer, redact(err))
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: the module is over %d bytes", errBlobTransfer, maxBytes)
	}
	return body, nil
}

// redact strips the URL from a transport error. A presigned URL is a bearer
// credential for its object until it expires, so it never reaches a log or a
// response.
func redact(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
