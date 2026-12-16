package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

func record(item, name, source, target string) Record {
	return Record{
		Item:       item,
		Name:       name,
		SourceText: source,
		Source:     []apiclient.SyncSegment{{ID: "s", Runs: []apiclient.SyncRun{{Text: &apiclient.SyncTextRun{Text: source}}}}},
		Target:     []apiclient.SyncSegment{{ID: "t", Runs: []apiclient.SyncRun{{Text: &apiclient.SyncTextRun{Text: target}}}}},
		Provenance: Provenance{Origin: OriginAI, Engine: "pseudo-ai", Review: "draft"},
	}
}

// publish writes a publication of records into dir in the bundle layout and
// returns the manifest digest.
func publish(t *testing.T, dir string, records map[string][]Record) string {
	t.Helper()
	m := Manifest{Workspace: "ws", Project: "proj", Stream: "main"}
	for _, locale := range []string{"nb", "qpa"} {
		recs, ok := records[locale]
		if !ok {
			continue
		}
		obj, err := EncodeObject(recs)
		require.NoError(t, err)
		digest := Digest(obj)
		write(t, filepath.Join(dir, ObjectKey(digest)), obj)
		sum := LocaleSummary{Locale: locale, Admitted: len(recs)}
		for _, r := range recs {
			sum.Provenance.Add(r.Provenance)
		}
		m.Locales = append(m.Locales, sum)
		m.Entries = append(m.Entries, Entry{Locale: locale, Object: digest, Size: int64(len(obj)), Records: len(recs)})
	}
	body, digest, err := EncodeManifest(m)
	require.NoError(t, err)
	write(t, filepath.Join(dir, ManifestKey(digest)), body)
	ptr, err := EncodePointer(Pointer{Manifest: digest, Workspace: "ws", Project: "proj", Stream: "main", PublishedAt: time.Unix(1, 0).UTC()})
	require.NoError(t, err)
	write(t, filepath.Join(dir, LatestKey("main")), ptr)
	return digest
}

func write(t *testing.T, path string, body []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, body, 0o644))
}

// TestBundle_SameContentSameDigest pins content addressing: the same records
// give the same object and manifest bytes, so a publication with no change
// has the digest of the one before it.
func TestBundle_SameContentSameDigest(t *testing.T) {
	recs := map[string][]Record{"qpa": {record("a.md", "p1", "Hello", "[Ĥéļļö]")}}
	a := publish(t, t.TempDir(), recs)
	b := publish(t, t.TempDir(), recs)
	assert.Equal(t, a, b)

	recs["qpa"][0].Target[0].Runs[0].Text.Text = "[Ĥéļļö!]"
	assert.NotEqual(t, a, publish(t, t.TempDir(), recs))
}

// TestReader_OpensAPointerAndVerifiesDigests pins the reader: a pointer leads
// to its manifest, each record set is verified against its digest, and only
// the locales asked for are fetched.
func TestReader_OpensAPointerAndVerifiesDigests(t *testing.T) {
	dir := t.TempDir()
	digest := publish(t, dir, map[string][]Record{
		"nb":  {record("a.md", "p1", "Hello", "Hei"), record("b.md", "p1", "Bye", "Ha det")},
		"qpa": {record("a.md", "p1", "Hello", "[Ĥéļļö]")},
	})
	var fetched []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path)
		http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/content/ws/proj/"))))
	}))
	defer srv.Close()

	var rd Reader
	rd.Parallel = 1
	b, err := rd.Open(context.Background(), LatestURL(srv.URL+"/"+ProjectPrefix("ws", "proj"), "main"))
	require.NoError(t, err)
	assert.Equal(t, digest, b.Digest)
	assert.Equal(t, []string{"nb", "qpa"}, b.Locales())

	var got []string
	require.NoError(t, b.Records(context.Background(), []string{"nb"}, func(locale string, rec Record) error {
		got = append(got, locale+":"+rec.Item+":"+rec.Target[0].Runs[0].Text.Text)
		return nil
	}))
	assert.Equal(t, []string{"nb:a.md:Hei", "nb:b.md:Ha det"}, got)
	assert.Len(t, fetched, 3, "the pointer, the manifest and the one record set of nb")

	t.Run("a manifest by its own URL", func(t *testing.T) {
		b, err := rd.Open(context.Background(), srv.URL+"/content/ws/proj/"+ManifestKey(digest))
		require.NoError(t, err)
		assert.Equal(t, digest, b.Digest)
	})

	t.Run("a record set that does not match its digest is refused", func(t *testing.T) {
		obj := filepath.Join(dir, ObjectKey(b.Manifest.Entries[0].Object))
		body, err := os.ReadFile(obj)
		require.NoError(t, err)
		bad, err := EncodeObject([]Record{record("a.md", "p1", "Hello", "Hei!")})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(obj, bad, 0o644))
		defer func() { _ = os.WriteFile(obj, body, 0o644) }()
		err = b.Records(context.Background(), []string{"nb"}, func(string, Record) error { return nil })
		require.ErrorContains(t, err, "has digest")
		assert.False(t, Unreachable(err), "a wrong bundle is not an outage")
	})

	t.Run("a host that fails is unreachable", func(t *testing.T) {
		down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "down", http.StatusBadGateway)
		}))
		defer down.Close()
		_, err := rd.Open(context.Background(), LatestURL(down.URL+"/"+ProjectPrefix("ws", "proj"), "main"))
		require.Error(t, err)
		assert.True(t, Unreachable(err))
	})

	t.Run("a file path", func(t *testing.T) {
		b, err := rd.Open(context.Background(), filepath.Join(dir, LatestKey("main")))
		require.NoError(t, err)
		assert.Equal(t, digest, b.Digest)
		var n int
		require.NoError(t, b.Records(context.Background(), []string{"qpa"}, func(string, Record) error { n++; return nil }))
		assert.Equal(t, 1, n)
	})

	t.Run("a pointer on disk cannot lead outside its bundle", func(t *testing.T) {
		// A copy of the real manifest sits beside the bundle, so only the
		// confinement stops the reader from opening it.
		outside := filepath.Join(filepath.Dir(dir), "outside")
		body, err := os.ReadFile(filepath.Join(dir, ManifestKey(digest)))
		require.NoError(t, err)
		write(t, filepath.Join(outside, "m.json"), body)
		ptr, err := json.Marshal(Pointer{Kind: KindPointer, Version: Version, Manifest: digest, ManifestURL: "../../../outside/m.json"})
		require.NoError(t, err)
		path := filepath.Join(dir, LatestKey("escape"))
		write(t, path, ptr)
		_, err = rd.Open(context.Background(), path)
		require.ErrorContains(t, err, "outside the bundle")
	})

	t.Run("a bundle on disk is read only inside its directory", func(t *testing.T) {
		// within is the first guard; rootpath holds a file read to the
		// publication's directory even when a URL gets past it.
		root := rootAbove(&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(dir, LatestKey("main")))}, 3)
		outside := &url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(filepath.Dir(dir), "outside", "m.json"))}
		_, err := rd.get(context.Background(), outside, maxDocument, root)
		_, escaped := errors.AsType[*rootpath.EscapeError](err)
		assert.True(t, escaped, "want an escape error, got %v", err)
	})
}

// TestReader_StaysInsideTheBundle pins where a bundle can lead the reader:
// only to documents of its own publication, on the scheme and host of the ref
// it was given. A pointer that names another host, a file, or a path that
// climbs out of the publication is refused before anything is fetched from
// it.
func TestReader_StaysInsideTheBundle(t *testing.T) {
	dir := t.TempDir()
	digest := publish(t, dir, map[string][]Record{"qpa": {record("a.md", "p1", "Hello", "[Ĥéļļö]")}})
	manifest, err := os.ReadFile(filepath.Join(dir, ManifestKey(digest)))
	require.NoError(t, err)

	var elsewhere []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = append(elsewhere, r.URL.Path)
		_, _ = w.Write(manifest)
	}))
	defer other.Close()

	tests := []struct {
		name        string
		manifestURL string
		want        string
	}{
		{name: "another host", manifestURL: other.URL + "/content/ws/proj/" + ManifestKey(digest), want: "is not on"},
		{name: "a file from an http ref", manifestURL: "file://" + filepath.ToSlash(filepath.Join(dir, ManifestKey(digest))), want: "is not on"},
		{name: "a path that climbs out", manifestURL: "../../../../other/" + ManifestKey(digest), want: "outside the bundle"},
		{name: "an encoded climb", manifestURL: "../../%2e%2e/proj/" + ManifestKey(digest), want: "outside the bundle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ptr, err := json.Marshal(Pointer{Kind: KindPointer, Version: Version, Manifest: digest, ManifestURL: tt.manifestURL})
			require.NoError(t, err)
			cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/latest.json") {
					_, _ = w.Write(ptr)
					return
				}
				http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/content/ws/proj/"))))
			}))
			defer cdn.Close()
			var rd Reader
			_, err = rd.Open(context.Background(), LatestURL(cdn.URL+"/"+ProjectPrefix("ws", "proj"), "main"))
			require.ErrorContains(t, err, tt.want)
			assert.False(t, Unreachable(err), "a bundle that leads elsewhere is refused, not an outage")
		})
	}
	assert.Empty(t, elsewhere, "nothing is fetched from another host")
}

// TestReader_FollowsNoRedirect pins that a 3xx is an error naming where it
// pointed, never a fetch from there: a redirect would lead the reader past
// the checks on its pointer and manifest. A client the caller supplies is
// held to the same rule.
func TestReader_FollowsNoRedirect(t *testing.T) {
	var elsewhere []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = append(elsewhere, r.URL.Path)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer other.Close()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer cdn.Close()

	for _, rd := range []Reader{{}, {Client: &http.Client{}}} {
		_, err := rd.Open(context.Background(), LatestURL(cdn.URL+"/"+ProjectPrefix("ws", "proj"), "main"))
		require.Error(t, err)
		redirect, ok := errors.AsType[*RedirectError](err)
		require.True(t, ok, "a redirect is refused: %v", err)
		assert.Equal(t, http.StatusFound, redirect.StatusCode)
		assert.Contains(t, redirect.Location, other.URL)
		assert.False(t, Unreachable(err), "a redirect is refused, not an outage")
	}
	assert.Empty(t, elsewhere, "nothing is fetched from where the redirect points")
}

// TestReader_RefusesPlainHTTPToAnotherHost pins the transport: a bundle is
// read over https, or over http only from this machine.
func TestReader_RefusesPlainHTTPToAnotherHost(t *testing.T) {
	var rd Reader
	_, err := rd.Open(context.Background(), "http://cdn.example.com/content/ws/proj/streams/main/latest.json")
	require.ErrorContains(t, err, "over https")
}

// TestBar_Admits pins the delivery bar's conditions.
func TestBar_Admits(t *testing.T) {
	ai := Provenance{Origin: OriginAI, Review: "draft"}
	failing := Provenance{Origin: OriginAI, Review: "translated", Checks: Checks{Failing: 1}}
	human := Provenance{Origin: OriginHuman, Review: "established"}

	anyPassing := Bar{NoFailingChecks: true}
	ok, _ := anyPassing.Admits(ai)
	assert.True(t, ok)
	ok, why := anyPassing.Admits(failing)
	assert.False(t, ok)
	assert.Equal(t, "checks", why)

	translated := Bar{MinReview: "translated"}
	ok, why = translated.Admits(ai)
	assert.False(t, ok)
	assert.Equal(t, "review", why)
	ok, _ = translated.Admits(human)
	assert.True(t, ok)

	humanOnly := Bar{Origins: []string{OriginHuman, OriginMemory}}
	ok, why = humanOnly.Admits(ai)
	assert.False(t, ok)
	assert.Equal(t, "origin", why)
}
