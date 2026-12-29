package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"google.golang.org/protobuf/proto"
)

// Content goes to object storage, not through the API.
//
// A push asks for presigned PUTs, named by the content hash of the bytes it is
// about to send, and writes them to the store itself. That keeps bulk transfer
// off the interactive server, with its 2 MiB limit on a request, and lets
// uploads run in parallel. The venue checks what it received by hash at commit,
// so a wrong object refuses the push.
//
// The proxy path is for a deployment whose blob store is a directory.

// The numbers below come from current object-storage guidance rather than from
// taste. Two of them decide a third, so they are set together.
//
// Multipart is not used. S3 recommends it for objects of 100 MB and up, with
// parts of at least 5 MB. A chunk here is far smaller, so multipart would add a
// protocol of two phases and a cleanup for no gain. A smaller chunk makes a
// failed upload cheaper at this size.
const (
	// uploadWindow is how many chunks are held and uploaded at once. It bounds
	// the producer's memory (window × the compressed size of a chunk) and the
	// number of URLs asked for in one grant.
	//
	// It matches uploadConcurrency so that every chunk staged is a chunk in
	// flight: a larger window would hold bytes waiting for a slot, which is
	// memory spent on nothing.
	uploadWindow = 8

	// uploadConcurrency is how many direct PUTs run at a time. Guidance puts
	// the useful range at 5–10 parallel uploads, tuned to the network; 8 sits
	// in it without assuming a fat pipe.
	//
	// The proxy path is not parallelised at all: its whole cost is the load it
	// puts on the interactive server, which is the thing being removed.
	uploadConcurrency = 8
)

// TransportDirect and TransportProxy are the two ways a chunk reaches storage.
const (
	TransportDirect = "direct"
	TransportProxy  = "proxy"
)

// stagedChunk is one chunk, marshaled, compressed and named by its content,
// waiting for the grant that lets it be written.
type stagedChunk struct {
	Index       int
	ContentType string
	RecordCount int
	Hash        string
	Data        []byte
}

// ChunkRefOf is what the manifest records about a chunk once it has landed.
func (s stagedChunk) ref() ChunkRef {
	return ChunkRef{
		Index:       s.Index,
		ContentType: s.ContentType,
		Hash:        s.Hash,
		RecordCount: s.RecordCount,
		ByteSize:    int64(len(s.Data)),
	}
}

// stageChunk marshals and compresses one chunk and names it by its bytes.
//
// The name is a plain SHA-256 of the exact bytes uploaded, which is what the
// blob store keys on and what the worker resolves. It is deliberately NOT
// model.ComputeContentHash: that TrimSpace-normalizes its input, which corrupts
// the digest of compressed binary data.
func (c *Client) stageChunk(index int, chunk *pb.SyncChunk) (*stagedChunk, error) {
	data, err := proto.Marshal(chunk)
	if err != nil {
		return nil, fmt.Errorf("marshal chunk: %w", err)
	}
	if c.compressor != nil {
		data, err = c.compressor.Compress(data)
		if err != nil {
			return nil, fmt.Errorf("compress chunk: %w", err)
		}
	}
	sum := sha256.Sum256(data)
	return &stagedChunk{
		Index:       index,
		ContentType: chunk.ContentType,
		RecordCount: int(chunk.RecordCount),
		Hash:        hex.EncodeToString(sum[:]),
		Data:        data,
	}, nil
}

// uploadGrant is the venue's answer about a set of content hashes.
type uploadGrant struct {
	Transport string            `json:"transport"`
	URLs      map[string]string `json:"urls"`
	// Headers holds, per hash, the headers its URL was signed with. The
	// object store refuses the upload without them.
	Headers map[string]map[string]string `json:"headers"`
	Have    []string                     `json:"have"`
}

// requestUploadURLs asks for a presigned PUT per hash the venue does not
// already hold. It says it sends the checksum headers, so each URL comes back
// signed with its chunk's SHA-256 and the store takes no other bytes under it.
func (c *Client) requestUploadURLs(ctx context.Context, hashes []string) (*uploadGrant, error) {
	body, err := json.Marshal(map[string]any{"hashes": hashes, "checksum": "sha256"})
	if err != nil {
		return nil, fmt.Errorf("marshal upload request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.streamPrefix()+"/push/uploads", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// The request signs URLs and stores nothing.
	resp, err := c.Do(sameEffect(httpReq))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, NewStatusError("push uploads", resp.StatusCode, b)
	}
	var grant uploadGrant
	if err := json.NewDecoder(resp.Body).Decode(&grant); err != nil {
		return nil, fmt.Errorf("decode upload grant: %w", err)
	}
	return &grant, nil
}

// uploadWindowOfChunks writes one window of staged chunks and returns their
// manifest refs.
//
// A window is the unit of both memory and parallelism: its chunks are held
// while they upload and released after, and one grant covers all of them.
func (c *Client) uploadWindowOfChunks(ctx context.Context, uploadID string, window []*stagedChunk) ([]ChunkRef, error) {
	if len(window) == 0 {
		return nil, nil
	}

	hashes := make([]string, 0, len(window))
	for _, ch := range window {
		hashes = append(hashes, ch.Hash)
	}

	grant, err := c.requestUploadURLs(ctx, hashes)
	if err != nil {
		// A venue too old to grant URLs still takes the proxy. The push slows
		// down; it does not fail.
		grant = &uploadGrant{Transport: TransportProxy}
	}

	held := map[string]bool{}
	for _, h := range grant.Have {
		held[h] = true
	}

	refs := make([]ChunkRef, len(window))
	errs := make([]error, len(window))
	sem := make(chan struct{}, uploadConcurrency)
	var wg sync.WaitGroup

	for i, ch := range window {
		refs[i] = ch.ref()
		// The store has these bytes: the key is their hash. A push retried after
		// a failed commit sends nothing again.
		if held[ch.Hash] {
			continue
		}

		url, direct := grant.URLs[ch.Hash]
		if !direct {
			// The proxy path is sequential. In parallel it would put the load
			// on the interactive server that direct uploads take off it.
			errs[i] = c.putProxied(ctx, uploadID, ch)
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			errs[i] = c.putDirect(ctx, url, grant.Headers[ch.Hash], ch.Data)
		})
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("upload chunk %d: %w", window[i].Index, err)
		}
	}
	return refs, nil
}

// putDirect writes a chunk to object storage through its presigned URL.
//
// The request carries no credential of ours. The URL is the grant, for one key
// named by the hash of the content. c.Do is not used, because it attaches this
// client's authorization. The object store must not see that, and some reject it
// beside a presigned signature.
func (c *Client) putDirect(ctx context.Context, url string, headers map[string]string, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(data))

	// The key is the hash of the content.
	resp, err := send(c.httpClient, sameEffect(req))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("direct upload HTTP %d", resp.StatusCode)
	}
	return nil
}

// UploadBlob sends the bytes of an asset to uploadURL, the address and the
// headers that GetAssetUploadURL returned. An address of the server itself gets
// this client's credential, and any other address gets none: a presigned URL is
// the grant (UploadBlob).
func (c *Client) UploadBlob(ctx context.Context, uploadURL string, headers map[string]string, data []byte, contentType string) error {
	path, ours := c.ownAPIPath(uploadURL)
	if !ours {
		return UploadBlob(ctx, uploadURL, headers, data, contentType)
	}
	tries := newOutage(Repeats{}).tries()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL()+path, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", contentType)
		// The server stores the bytes under their hash.
		resp, err := c.Do(sameEffect(req))
		if err != nil {
			return err
		}
		refusal, _ := io.ReadAll(io.LimitReader(resp.Body, maxPeek))
		resp.Body.Close()
		if resp.StatusCode < 300 {
			return nil
		}
		refused := NewStatusError("upload", resp.StatusCode, refusal)
		if resp.StatusCode != http.StatusTooManyRequests {
			return refused
		}
		// The server takes a number of files a minute. The next one waits.
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		if ok, err := tries.wait(ctx, time.Duration(seconds)*time.Second); err != nil {
			return err
		} else if !ok {
			return refused
		}
	}
}

// UploadBlob writes an asset to object storage through its presigned URL, with
// the headers the URL was signed with. The key is the hash of the content.
func UploadBlob(ctx context.Context, url string, headers map[string]string, data []byte, contentType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := send(http.DefaultClient, sameEffect(req))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("upload failed: HTTP %d", resp.StatusCode)
	}
	return nil
}

// putProxied writes a chunk through the API, for a deployment whose blob store
// is a directory.
func (c *Client) putProxied(ctx context.Context, uploadID string, ch *stagedChunk) error {
	u := c.streamPrefix() + fmt.Sprintf("/push/chunks/%s/%d", uploadID, ch.Index)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(ch.Data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	// The server stores the chunk under the hash of its content.
	resp, err := c.Do(sameEffect(req))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chunk upload HTTP %d", resp.StatusCode)
	}
	return nil
}
