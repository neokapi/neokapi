package venue

import (
	"testing"

	"github.com/stretchr/testify/assert"

	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

func TestComputeContextEntryHash_SourceOnlyChangesTheHash(t *testing.T) {
	plain := &pb.SyncContextEntry{Name: "build", Channel: "desktop"}
	only := &pb.SyncContextEntry{Name: "build", Channel: "desktop", SourceOnly: true}
	assert.NotEqual(t, ComputeContextEntryHash(plain), ComputeContextEntryHash(only))
}

func TestComputeContextEntryHash_ConstraintsChangeTheHash(t *testing.T) {
	plain := &pb.SyncContextEntry{Name: "build", Channel: "desktop"}
	limited := &pb.SyncContextEntry{Name: "build", Channel: "desktop", ConstraintsJson: []byte(`{"max_chars":30}`)}
	wider := &pb.SyncContextEntry{Name: "build", Channel: "desktop", ConstraintsJson: []byte(`{"max_chars":40}`)}
	assert.NotEqual(t, ComputeContextEntryHash(plain), ComputeContextEntryHash(limited))
	assert.NotEqual(t, ComputeContextEntryHash(limited), ComputeContextEntryHash(wider))
}
