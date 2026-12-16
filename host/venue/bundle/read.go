package bundle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/rootpath"
)

// Bundle is a publication a reader opened: its manifest, verified against the
// digest it was named by, and where its objects sit.
type Bundle struct {
	Manifest Manifest
	// Digest is the manifest's digest.
	Digest string
	// Pointer is the pointer the bundle was opened through, when it was.
	Pointer *Pointer

	manifestURL *url.URL
	// root is the publication's directory (content/<ws>/<project>/), and
	// every URL the bundle leads the reader to stays beneath it.
	root   *url.URL
	reader *Reader
}

// Reader fetches bundles over HTTPS, or from files.
type Reader struct {
	// Client is the HTTP client; nil uses one with a timeout.
	Client *http.Client
	// Parallel bounds the objects fetched at once; 0 is 8.
	Parallel int
}

// maxDocument bounds a pointer or manifest; maxObject bounds a record set.
const (
	maxDocument = 32 << 20
	maxObject   = 512 << 20
)

// Open opens the publication ref names: the URL or path of a pointer or a
// manifest. A manifest named by its own URL is verified against the digest
// its file name carries; one reached through a pointer, against the pointer's.
func (r *Reader) Open(ctx context.Context, ref string) (*Bundle, error) {
	u, err := parseRef(ref)
	if err != nil {
		return nil, err
	}
	body, err := r.get(ctx, u, maxDocument, rootAbove(u, 1))
	if err != nil {
		// A pointer that is not there names a bundle nobody has published
		// yet. A CDN in front of a private bucket answers 403 for it, not
		// 404. Either way it falls back like a CDN that cannot be reached,
		// since a target language must never fail a build. A missing object
		// inside a bundle that is there stays an error.
		if se, ok := errors.AsType[*StatusError](err); ok && (se.StatusCode == http.StatusNotFound || se.StatusCode == http.StatusForbidden) {
			return nil, fmt.Errorf("%w: %w", ErrNotPublished, err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotPublished, err)
		}
		return nil, err
	}
	var head struct {
		Kind    string `json:"kind"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return nil, fmt.Errorf("read %s: %w", redact(u), err)
	}
	if head.Version != Version {
		return nil, fmt.Errorf("%s is bundle format version %d; this kapi reads version %d", redact(u), head.Version, Version)
	}
	switch head.Kind {
	case KindPointer:
		var p Pointer
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, fmt.Errorf("read %s: %w", redact(u), err)
		}
		if !ValidDigest(p.Manifest) {
			return nil, fmt.Errorf("%s names no manifest digest", redact(u))
		}
		rel := p.ManifestURL
		if rel == "" {
			rel = "../../" + ManifestKey(p.Manifest)
		}
		root := rootAbove(u, 3)
		mu, err := u.Parse(rel)
		if err != nil {
			return nil, fmt.Errorf("read %s: manifest_url: %w", redact(u), err)
		}
		if err := within(root, mu); err != nil {
			return nil, fmt.Errorf("read %s: manifest_url: %w", redact(u), err)
		}
		b, err := r.openManifest(ctx, mu, p.Manifest, root)
		if err != nil {
			return nil, err
		}
		b.Pointer = &p
		return b, nil
	case KindManifest:
		digest := strings.TrimSuffix(pathBase(u), ".json")
		if !ValidDigest(digest) {
			return nil, fmt.Errorf("%s is a manifest whose name is not its digest, so it cannot be verified", redact(u))
		}
		return r.manifestFrom(u, body, digest, rootAbove(u, 2))
	default:
		return nil, fmt.Errorf("%s is neither a bundle pointer nor a manifest", redact(u))
	}
}

func (r *Reader) openManifest(ctx context.Context, u *url.URL, digest string, root *url.URL) (*Bundle, error) {
	body, err := r.get(ctx, u, maxDocument, root)
	if err != nil {
		return nil, err
	}
	return r.manifestFrom(u, body, digest, root)
}

func (r *Reader) manifestFrom(u *url.URL, body []byte, digest string, root *url.URL) (*Bundle, error) {
	if got := Digest(body); got != digest {
		return nil, fmt.Errorf("the manifest at %s has digest %s, not %s", redact(u), got, digest)
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("read %s: %w", redact(u), err)
	}
	if m.Kind != KindManifest || m.Version != Version {
		return nil, fmt.Errorf("%s is not a version %d manifest", redact(u), Version)
	}
	for _, e := range m.Entries {
		if !ValidDigest(e.Object) {
			return nil, fmt.Errorf("the manifest at %s names an object %q that is not a digest", redact(u), e.Object)
		}
	}
	return &Bundle{Manifest: m, Digest: digest, manifestURL: u, root: root, reader: r}, nil
}

// Locales are the languages the publication holds.
func (b *Bundle) Locales() []string {
	out := make([]string, 0, len(b.Manifest.Locales))
	for _, l := range b.Manifest.Locales {
		out = append(out, l.Locale)
	}
	return out
}

// Records fetches the record sets of locales (every locale when empty),
// verifies each against its digest, and calls fn for each record, one record
// set at a time in manifest order. fn is never called concurrently.
func (b *Bundle) Records(ctx context.Context, locales []string, fn func(locale string, rec Record) error) error {
	var entries []Entry
	for _, e := range b.Manifest.Entries {
		if len(locales) == 0 || slices.Contains(locales, e.Locale) {
			entries = append(entries, e)
		}
	}
	bodies := make([][]byte, len(entries))
	errs := make([]error, len(entries))
	parallel := b.reader.Parallel
	if parallel <= 0 {
		parallel = 8
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for i, e := range entries {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			u, err := b.root.Parse(ObjectKey(e.Object))
			if err == nil {
				err = within(b.root, u)
			}
			if err != nil {
				errs[i] = err
				return
			}
			body, err := b.reader.get(ctx, u, maxObject, b.root)
			if err != nil {
				errs[i] = err
				cancel()
				return
			}
			if got := Digest(body); got != e.Object {
				errs[i] = fmt.Errorf("the object at %s has digest %s, not %s", redact(u), got, e.Object)
				cancel()
				return
			}
			bodies[i] = body
		})
	}
	wg.Wait()
	// The fetch that failed first cancels the others, so the error is the
	// first one the cancel did not cause.
	if err := firstCause(errs); err != nil {
		return err
	}
	for i, e := range entries {
		if err := DecodeObject(bytes.NewReader(bodies[i]), func(rec Record) error {
			return fn(e.Locale, rec)
		}); err != nil {
			return fmt.Errorf("object %s: %w", e.Object, err)
		}
		bodies[i] = nil
	}
	return nil
}

// firstCause is the first of errs that is not a cancellation, or the first
// of them when every one is.
func firstCause(errs []error) error {
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, context.Canceled) {
			return err
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// ErrNotPublished is a pointer or manifest that is not there: no bundle has
// been published under that name yet.
var ErrNotPublished = errors.New("no bundle is published there")

// Unreachable reports whether err is the bundle's host not answering,
// answering with a server error, or holding no bundle yet, rather than a
// bundle that is wrong. A pull falls back on all three.
func Unreachable(err error) bool {
	if errors.Is(err, ErrNotPublished) {
		return true
	}
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.StatusCode >= 500
	}
	var netErr net.Error
	var urlErr *url.Error
	return errors.As(err, &netErr) || errors.As(err, &urlErr)
}

// StatusError is an HTTP answer other than 200.
type StatusError struct {
	URL        string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("GET %s: HTTP %d", e.URL, e.StatusCode)
}

// client is the HTTP client the reader fetches with. It follows no redirect,
// whoever supplied it: a redirect would take the reader to a URL the checks
// on the pointer and the manifest never saw, so a 3xx is an error.
func (r *Reader) client() *http.Client {
	c := http.Client{Timeout: 2 * time.Minute}
	if r.Client != nil {
		c = *r.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// RedirectError is a bundle URL that answered with a redirect, which the
// reader does not follow.
type RedirectError struct {
	URL        string
	StatusCode int
	Location   string
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("GET %s: HTTP %d redirects to %s, and a bundle is read only where its ref and pointer name", e.URL, e.StatusCode, e.Location)
}

// get reads u. A file URL is read only inside root's directory, so a pointer
// or manifest on disk cannot lead the reader to a file outside its bundle.
func (r *Reader) get(ctx context.Context, u *url.URL, limit int64, root *url.URL) ([]byte, error) {
	if u.Scheme == "file" {
		if root == nil || root.Scheme != "file" {
			return nil, fmt.Errorf("%s: a file is read only from a bundle on disk", redact(u))
		}
		f, err := rootpath.OpenRegular(filepath.FromSlash(root.Path), filepath.FromSlash(u.Path))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return readLimited(f, limit, u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		loc := resp.Header.Get("Location")
		if lu, err := url.Parse(loc); err == nil {
			loc = redact(u.ResolveReference(lu))
		}
		return nil, &RedirectError{URL: redact(u), StatusCode: resp.StatusCode, Location: loc}
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, &StatusError{URL: redact(u), StatusCode: resp.StatusCode}
	}
	return readLimited(resp.Body, limit, u)
}

func readLimited(rd io.Reader, limit int64, u *url.URL) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(rd, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", redact(u), limit)
	}
	return b, nil
}

// parseRef reads ref as an https URL, an http URL to this machine, a file URL
// or a path.
func parseRef(ref string) (*url.URL, error) {
	if !strings.Contains(ref, "://") {
		abs, err := filepath.Abs(ref)
		if err != nil {
			return nil, err
		}
		return &url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}, nil
	}
	u, err := url.Parse(ref)
	if err != nil {
		return nil, fmt.Errorf("bundle %q: %w", ref, err)
	}
	switch u.Scheme {
	case "https", "file":
		return u, nil
	case "http":
		if loopback(u.Hostname()) {
			return u, nil
		}
		return nil, fmt.Errorf("bundle %s: a bundle is read over https, or over http only from this machine", redact(u))
	default:
		return nil, fmt.Errorf("bundle %s: unsupported scheme %q", redact(u), u.Scheme)
	}
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func pathBase(u *url.URL) string {
	p := u.Path
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		p = p[i+1:]
	}
	return p
}

// redact is u without its query and credentials, for messages.
func redact(u *url.URL) string {
	c := *u
	c.User, c.RawQuery, c.Fragment = nil, "", ""
	return c.String()
}

// LatestURL is the URL of the latest pointer of a stream, under a project's
// delivery root (for example https://cdn.example.com/content/<workspace
// id>/<project id>).
func LatestURL(root, stream string) string {
	return strings.TrimSuffix(root, "/") + "/" + LatestKey(stream)
}

// rootAbove is the directory the given number of levels above the document
// u names, as a URL ending in a slash: 1 is the directory holding it. A
// pointer sits three levels below its publication's directory
// (streams/<stream>/latest.json) and a manifest two (manifests/<digest>.json).
func rootAbove(u *url.URL, levels int) *url.URL {
	c := *u
	p := u.Path
	for range levels {
		p = path.Dir(p)
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	c.Path, c.RawPath, c.RawQuery, c.Fragment, c.ForceQuery = p, "", "", "", false
	return &c
}

// within refuses a URL a bundle leads to that leaves its publication: another
// scheme or host than the ref the reader was given, a path outside the
// publication's directory, or one that only gets there through dot segments.
// So a pointer or manifest can name nothing but its own bundle's documents.
func within(root, u *url.URL) error {
	if u.Scheme != root.Scheme || u.Host != root.Host || u.User.String() != root.User.String() {
		return fmt.Errorf("%s is not on %s, where the bundle is", redact(u), redact(root))
	}
	if path.Clean(u.Path) != u.Path || strings.Contains(u.EscapedPath(), "%2") || !strings.HasPrefix(u.Path, root.Path) {
		return fmt.Errorf("%s is outside the bundle at %s", redact(u), redact(root))
	}
	return nil
}
