package safeio

import (
	"archive/zip"
	"bytes"
	"hash/crc32"
	"io"
	"math"
	"strings"
)

// ZipLimits bounds a zip-container parse against the four classic archive
// attack classes: an oversized single entry, a decompression (zip) bomb, an
// oversized total payload, and an entry-count flood. The semantics mirror
// Apache POI's ZipSecureFile, which is the canonical Java implementation:
//
//   - MaxEntrySize: POI setMaxEntrySize (per-entry uncompressed cap).
//   - MinInflateRatio: POI setMinInflateRatio (compressed/uncompressed; below
//     this an entry is treated as a bomb). POI's default is 0.01 (100:1).
//   - MaxTotalSize: cumulative uncompressed cap across the archive.
//   - MaxEntries: entry-count cap.
//
// The zero value is not useful; use [DefaultZipLimits], compose from a
// [Budget], or fill the fields and let withDefaults backfill zero fields.
type ZipLimits struct {
	// MaxEntrySize caps a single entry's uncompressed bytes.
	MaxEntrySize int64
	// MaxTotalSize caps the cumulative uncompressed bytes of all entries.
	MaxTotalSize int64
	// MinInflateRatio is the minimum allowed compressed/uncompressed ratio.
	// An entry that inflates more aggressively (ratio below this, past the
	// grace size) is rejected as a zip bomb.
	MinInflateRatio float64
	// MaxEntries caps the number of entries in the archive.
	MaxEntries int
	// MaxDepth caps the nesting of an entry read as XML.
	MaxDepth int
}

// DefaultZipLimits is the canonical set of zip limits, applied identically
// across CLI, server, and WASM (see the package doc).
var DefaultZipLimits = ZipLimits{
	MaxEntrySize:    DefaultMaxEntrySize,
	MaxTotalSize:    DefaultMaxTotalSize,
	MinInflateRatio: DefaultMinInflateRatio,
	MaxEntries:      DefaultMaxEntries,
	MaxDepth:        DefaultMaxDepth,
}

// withDefaults returns a copy with any zero-valued field backfilled from the
// package defaults, so a partially-specified ZipLimits is still safe.
func (z ZipLimits) withDefaults() ZipLimits {
	if z.MaxEntrySize == 0 {
		z.MaxEntrySize = DefaultMaxEntrySize
	}
	if z.MaxTotalSize == 0 {
		z.MaxTotalSize = DefaultMaxTotalSize
	}
	if z.MinInflateRatio == 0 {
		z.MinInflateRatio = DefaultMinInflateRatio
	}
	if z.MaxEntries == 0 {
		z.MaxEntries = DefaultMaxEntries
	}
	if z.MaxDepth == 0 {
		z.MaxDepth = DefaultMaxDepth
	}
	return z
}

// clampToInt64 converts a uint64 to int64, saturating at math.MaxInt64 so a
// hostile Zip64 header that declares a size larger than int64 doesn't wrap to a
// negative diagnostic value.
func clampToInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

// CheckEntry validates a single zip entry's declared header sizes before any
// bytes are read: it rejects an entry whose declared uncompressed size exceeds
// MaxEntrySize, and an entry whose declared compression ratio is a bomb. This
// is the cheap up-front gate; [ZipLimits.OpenEntry] additionally enforces the
// caps on the *actual* stream, because a malicious header can lie.
func (z ZipLimits) CheckEntry(f *zip.File) error {
	z = z.withDefaults()
	if z.MaxEntrySize > 0 && f.UncompressedSize64 > uint64(z.MaxEntrySize) {
		return newLimitError(ErrEntryTooLarge, z.MaxEntrySize, clampToInt64(f.UncompressedSize64), f.Name)
	}
	if f.UncompressedSize64 > uint64(graceEntrySize) && f.CompressedSize64 > 0 {
		ratio := float64(f.CompressedSize64) / float64(f.UncompressedSize64)
		if ratio < z.MinInflateRatio {
			return newLimitError(ErrInflateRatio, 0, 0, f.Name)
		}
	}
	return nil
}

// CheckReader validates a whole archive up front using declared header sizes:
// the entry count against MaxEntries, every entry against [ZipLimits.CheckEntry],
// and the summed declared uncompressed size against MaxTotalSize. It catches
// honestly-declared bombs (including Zip64 headers claiming petabyte sizes)
// before a single byte is decompressed. Per-entry streaming enforcement
// (lying headers) is handled by [ZipLimits.OpenEntry] when each entry is read.
func (z ZipLimits) CheckReader(zr *zip.Reader) error {
	z = z.withDefaults()
	if z.MaxEntries > 0 && len(zr.File) > z.MaxEntries {
		return newLimitError(ErrTooManyEntries, int64(z.MaxEntries), int64(len(zr.File)), "")
	}
	var total uint64
	for _, f := range zr.File {
		if err := z.CheckEntry(f); err != nil {
			return err
		}
		total += f.UncompressedSize64
		if z.MaxTotalSize > 0 && total > uint64(z.MaxTotalSize) {
			return newLimitError(ErrTotalTooLarge, z.MaxTotalSize, clampToInt64(total), "")
		}
	}
	return nil
}

// OpenEntry opens a zip entry for reading, returning a reader that enforces the
// per-entry uncompressed-size cap and the inflate-ratio (zip-bomb) guard on the
// actual decompressed stream. Use this instead of f.Open() so a lying header
// cannot evade the caps. The returned ReadCloser must be closed by the caller.
func (z ZipLimits) OpenEntry(f *zip.File) (io.ReadCloser, error) {
	return z.NewGuard().Open(f)
}

// ReadEntry opens a zip entry with [ZipLimits.OpenEntry] and reads it fully,
// returning a typed [LimitError] if any cap is breached. It is the drop-in
// replacement for `f.Open()` followed by `io.ReadAll`.
func (z ZipLimits) ReadEntry(f *zip.File) ([]byte, error) {
	return z.NewGuard().ReadEntry(f)
}

// OpenXML opens an entry that holds XML with [ZipLimits.OpenEntry]. The reader
// also fails at an element nested deeper than MaxDepth (see [Budget.XMLReader]).
func (z ZipLimits) OpenXML(f *zip.File) (io.ReadCloser, error) {
	z = z.withDefaults()
	rc, err := z.OpenEntry(f)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{newXMLDepthReader(rc, z.MaxDepth, f.Name), rc}, nil
}

// ReadXML opens an entry with [ZipLimits.OpenXML] and reads it fully.
func (z ZipLimits) ReadXML(f *zip.File) ([]byte, error) {
	rc, err := z.OpenXML(f)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// ZipGuard is a stateful zip reader bound to a ZipLimits. Reading every entry
// through a single guard makes the cumulative MaxTotalSize and MaxEntries caps
// apply across the whole archive (not just per entry). Construct one with
// [ZipLimits.NewGuard] or [Budget.ZipGuard]. ZipGuard is not safe for
// concurrent use.
type ZipGuard struct {
	limits  ZipLimits
	total   int64 // cumulative uncompressed bytes streamed so far
	entries int
}

// NewGuard returns a stateful ZipGuard bound to z (defaults backfilled).
func (z ZipLimits) NewGuard() *ZipGuard {
	return &ZipGuard{limits: z.withDefaults()}
}

// Open opens an entry through the guard, enforcing the entry-count cap and the
// declared-header checks up front, and returning a streaming reader that
// enforces the per-entry size, inflate-ratio, and cumulative total-size caps.
func (g *ZipGuard) Open(f *zip.File) (io.ReadCloser, error) {
	g.entries++
	if g.limits.MaxEntries > 0 && g.entries > g.limits.MaxEntries {
		return nil, newLimitError(ErrTooManyEntries, int64(g.limits.MaxEntries), int64(g.entries), f.Name)
	}
	if err := g.limits.CheckEntry(f); err != nil {
		return nil, err
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	return &entryReader{
		rc:         rc,
		limits:     g.limits,
		compressed: clampToInt64(f.CompressedSize64),
		name:       f.Name,
		guard:      g,
	}, nil
}

// ReadEntry opens an entry through the guard and reads it fully.
func (g *ZipGuard) ReadEntry(f *zip.File) ([]byte, error) {
	rc, err := g.Open(f)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// entryReader wraps a zip entry's decompressing reader and enforces the size,
// ratio, and cumulative caps as bytes are produced.
type entryReader struct {
	rc         io.ReadCloser
	limits     ZipLimits
	compressed int64 // declared compressed size of this entry
	name       string
	n          int64 // uncompressed bytes read from this entry
	guard      *ZipGuard
}

// Read implements io.Reader. On any breach it returns a typed [LimitError] and
// stops, rather than handing back the over-cap bytes.
func (e *entryReader) Read(p []byte) (int, error) {
	n, err := e.rc.Read(p)
	if n > 0 {
		e.n += int64(n)
		if e.limits.MaxEntrySize > 0 && e.n > e.limits.MaxEntrySize {
			return 0, newLimitError(ErrEntryTooLarge, e.limits.MaxEntrySize, e.n, e.name)
		}
		if e.guard != nil {
			e.guard.total += int64(n)
			if e.limits.MaxTotalSize > 0 && e.guard.total > e.limits.MaxTotalSize {
				return 0, newLimitError(ErrTotalTooLarge, e.limits.MaxTotalSize, e.guard.total, e.name)
			}
		}
		// Inflate-ratio (zip-bomb) check against the actual stream. Only past
		// the grace size, so small highly-compressible entries don't trip it.
		if e.n > graceEntrySize && e.compressed > 0 {
			if float64(e.compressed)/float64(e.n) < e.limits.MinInflateRatio {
				return 0, newLimitError(ErrInflateRatio, 0, 0, e.name)
			}
		}
	}
	return n, err
}

// Close closes the underlying entry reader.
func (e *entryReader) Close() error { return e.rc.Close() }

// extTimeExtraID is the zip "extended timestamp" extra field (0x5455, "UT").
const extTimeExtraID = 0x5455

// RewriteHeader returns a copy of src for writing an entry whose content is
// rewritten: the sizes and checksum are cleared for the writer to fill, and
// any extended-timestamp field is dropped from the extra data.
//
// [zip.Writer.CreateHeader] appends an extended-timestamp field whenever the
// header carries a modification time, and [zip.Reader] fills that time in
// from the entry it read. Copying a read header without this would add one
// more field on every rewrite, so a document written twice would differ from
// one written once.
func RewriteHeader(src *zip.FileHeader) *zip.FileHeader {
	fh := *src
	fh.CompressedSize64 = 0
	fh.UncompressedSize64 = 0
	fh.CRC32 = 0
	fh.Extra = withoutExtraField(src.Extra, extTimeExtraID)
	return &fh
}

// CopyEntry writes the entry f to w with its compressed bytes as they are. An
// empty folder's entry is written without data: some programs store an empty
// compressed stream in it, which [zip.Writer.Copy] refuses to write. A folder's
// entry that holds data is an error, because the copy would lose the data.
func CopyEntry(w *zip.Writer, f *zip.File) error {
	if !strings.HasSuffix(f.Name, "/") || f.UncompressedSize64 > 0 {
		return w.Copy(f)
	}
	_, err := w.CreateHeader(RewriteHeader(&f.FileHeader))
	return err
}

// WriteStored writes an entry whose content is stored as it is, with no extra
// field and no data descriptor. OpenDocument and EPUB packages need this form
// for their mimetype entry, so that the type is at a fixed place at the start
// of the file.
func WriteStored(w *zip.Writer, name string, content []byte) error {
	fw, err := w.CreateRaw(&zip.FileHeader{
		Name:               name,
		Method:             zip.Store,
		CRC32:              crc32.ChecksumIEEE(content),
		CompressedSize64:   uint64(len(content)),
		UncompressedSize64: uint64(len(content)),
	})
	if err != nil {
		return err
	}
	_, err = fw.Write(content)
	return err
}

// RewriteEntry writes content to w as the entry f, deflated. When content is
// what f already contains, it copies the entry with its compressed bytes and
// its header as they are (CopyEntry).
func RewriteEntry(w *zip.Writer, f *zip.File, content []byte) error {
	same, err := entryContains(f, content)
	if err != nil {
		return err
	}
	if same {
		return CopyEntry(w, f)
	}
	fh := RewriteHeader(&f.FileHeader)
	fh.Method = zip.Deflate
	fw, err := w.CreateHeader(fh)
	if err != nil {
		return err
	}
	_, err = fw.Write(content)
	return err
}

// entryContains reports whether content is the content of the entry f. It reads
// the entry only when the size and the checksum of its header are those of
// content.
func entryContains(f *zip.File, content []byte) (bool, error) {
	if f.UncompressedSize64 != uint64(len(content)) || f.CRC32 != crc32.ChecksumIEEE(content) {
		return false, nil
	}
	was, err := ZipLimits{}.ReadEntry(f)
	return err == nil && bytes.Equal(was, content), err
}

// withoutExtraField returns extra with every field carrying id removed. A
// truncated trailing field is kept as it is.
func withoutExtraField(extra []byte, id uint16) []byte {
	var out []byte
	for rest := extra; len(rest) > 0; {
		if len(rest) < 4 {
			out = append(out, rest...)
			break
		}
		size := int(rest[2]) | int(rest[3])<<8
		if 4+size > len(rest) {
			out = append(out, rest...)
			break
		}
		if fieldID := uint16(rest[0]) | uint16(rest[1])<<8; fieldID != id {
			out = append(out, rest[:4+size]...)
		}
		rest = rest[4+size:]
	}
	return out
}
