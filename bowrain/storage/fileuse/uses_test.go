package fileuse_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
)

// storing is the methods of a file store that store a file or let a client store one.
var storing = map[string]bool{
	"Upload": true, "UploadStream": true, "GenerateUploadURL": true, "GenerateChecksumUploadURL": true,
	"GenerateChunkUploadURLs": true, "InitUpload": true, "StageChunk": true, "CommitUpload": true,
}

// TestEveryStoredFileHasAUse fails when a function stores a file and is not in this list.
// Add the function here with the columns that keep the key of its files, and each new
// column to uses in uses.go. The look before a deletion and the report then find it.
func TestEveryStoredFileHasAUse(t *testing.T) {
	pictures := []string{"assets.blob_key", "asset_variants.blob_key"}
	// The parts of a push are under a key of their own (staging.ChunkKey). They have no
	// row: the manifest of the push lists them.
	parts := []string{"translation_jobs.model"}
	known := map[string][]string{
		"server/handlers_assets.go grantBlobUpload":                pictures,
		"server/handlers_blob_upload.go HandleBlobUpload":          pictures,
		"server/handlers_contextscan.go HandleContextScanUploads":  {"context_scan_jobs.request"},
		"server/handlers_sync.go HandleSyncPushCommit":             {"translation_jobs.model"},
		"server/handlers_sync.go HandleSyncProxyChunkUpload":       parts,
		"server/handlers_sync_uploads.go HandleSyncPushUploads":    parts,
		"server/handlers_sync_uploads.go chunkTransport (no file)": nil,
	}
	for name, columns := range known {
		assert.Subset(t, fileuse.Columns(), columns, name)
	}

	got := map[string]bool{}
	files := token.NewFileSet()
	require.NoError(t, filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := filepath.ToSlash(strings.TrimPrefix(path, "../../"))
		if entry.IsDir() {
			// The stores themselves, and folders without Go code of the server.
			if name == "storage" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if method, ok := call.Fun.(*ast.SelectorExpr); ok && storing[method.Sel.Name] {
					got[name+" "+fn.Name.Name] = true
				}
				return true
			})
		}
		return nil
	}))
	for name := range got {
		_, stores := known[name]
		_, none := known[name+" (no file)"]
		assert.True(t, stores || none, "%s stores a file: add it to this list, with the columns that keep the key", name)
	}
	for name := range known {
		assert.True(t, got[strings.TrimSuffix(name, " (no file)")], "%s stores no file any more", name)
	}
}
