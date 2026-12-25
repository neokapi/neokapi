package client

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// pushed is what a venue received from one push.
type pushed struct {
	init   PushInitRequest
	chunks []*pb.SyncChunk
	commit PushCommitRequest
}

// pushTo runs one push against a venue that takes everything, and answers what
// it received and the push's own result.
func pushTo(t *testing.T, blocks map[string][]*model.Block, opts ...PushOption) (pushed, *SyncPushResponse) {
	t.Helper()
	var got pushed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/push/init"):
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&got.init))
			status := "diff_computed"
			if got.init.RootHash != "" {
				status = "unchanged"
			}
			_ = json.NewEncoder(w).Encode(PushInitResponse{UploadID: "up1", Status: status})
		case strings.Contains(r.URL.Path, "/push/chunks/"):
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			var chunk pb.SyncChunk
			assert.NoError(t, proto.Unmarshal(body, &chunk))
			got.chunks = append(got.chunks, &chunk)
		case strings.HasSuffix(r.URL.Path, "/push/commit"):
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&got.commit))
			_ = json.NewEncoder(w).Encode(SyncPushResponse{PushID: "p1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewWorkspaceClient(srv.URL, "ws", "p1", "tok")
	c.compressor = nil
	resp, err := c.Push(t.Context(), blocks, nil, nil, nil, opts...)
	require.NoError(t, err)
	return got, resp
}

func norwegian(unit, words string) venue.FileTranslation {
	return venue.FileTranslation{
		Item: "app.json", Unit: unit, Key: model.Variant("nb"),
		Edition: model.Edition{
			Runs:    []model.Run{{Text: &model.TextRun{Text: words}}},
			Derived: &model.Derivation{Rev: "r1"},
		},
	}
}

// Translations of the project's files travel in chunks of their own after the
// blocks, and a push that brings nothing else is never taken for unchanged.
func TestPushCarriesTranslations(t *testing.T) {
	block := model.NewBlock("b1", "Hello")
	for name, blocks := range map[string]map[string][]*model.Block{
		"beside blocks": {"app.json": {block}},
		"alone":         {},
	} {
		t.Run(name, func(t *testing.T) {
			want := norwegian("b1", "Hei")
			got, resp := pushTo(t, blocks, CarryTranslations([]venue.FileTranslation{want}))
			assert.Empty(t, got.init.RootHash)
			require.Len(t, got.chunks, len(blocks)+1)
			last := got.chunks[len(got.chunks)-1]
			assert.Equal(t, venue.TranslationsChunk, last.ContentType)
			assert.Equal(t, int32(1), last.RecordCount)
			require.Len(t, last.Translations, 1)
			back, err := venue.ProtoToTranslation(last.Translations[0])
			require.NoError(t, err)
			assert.Equal(t, want, back)

			require.Len(t, got.commit.Chunks, len(got.chunks))
			assert.Equal(t, venue.TranslationsChunk, got.commit.Chunks[len(got.chunks)-1].ContentType)
			assert.Equal(t, len(blocks), resp.BlocksUploaded, "a translation is no block")
			assert.Equal(t, len(blocks)+1, resp.ChunkCount)
		})
	}
}

// The chunks of translations have the limits of the chunks of blocks.
func TestPushSplitsTranslationsIntoChunks(t *testing.T) {
	count := func(t *testing.T, all []venue.FileTranslation) []int {
		t.Helper()
		got, _ := pushTo(t, nil, CarryTranslations(all))
		var sizes []int
		next := 0
		for i, chunk := range got.chunks {
			assert.Equal(t, i, got.commit.Chunks[i].Index)
			assert.LessOrEqual(t, proto.Size(chunk), proxyBodyCap)
			sizes = append(sizes, len(chunk.Translations))
			for _, st := range chunk.Translations {
				require.Equal(t, all[next].Unit, st.Unit)
				next++
			}
		}
		require.Equal(t, len(all), next)
		return sizes
	}
	var many, large []venue.FileTranslation
	for i := range 2*maxChunkRecords + 1 {
		many = append(many, norwegian(strconv.Itoa(i), "Hei"))
	}
	for i := range 3 {
		large = append(large, norwegian(strconv.Itoa(i), strings.Repeat("x", maxProxyChunkMarshaledBytes/2+1)))
	}
	assert.Equal(t, []int{maxChunkRecords, maxChunkRecords, 1}, count(t, many))
	assert.Equal(t, []int{1, 1, 1}, count(t, large))
}

// A preview is content alone, so it leaves the translations out.
func TestAPreviewCarriesNoTranslations(t *testing.T) {
	got, _ := pushTo(t, map[string][]*model.Block{"app.json": {model.NewBlock("b1", "Hello")}},
		CarryTranslations([]venue.FileTranslation{norwegian("b1", "Hei")}),
		AsPreview(venue.OverlayOrigin{Kind: venue.OriginPreview}, ""))
	assert.Empty(t, got.chunks, "the test's venue answers unchanged to a push with nothing but blocks")
	assert.NotEmpty(t, got.init.RootHash)
}
