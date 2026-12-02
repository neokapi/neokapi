package output

import (
	"bytes"
	"io"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type flagsOnly struct{ fs *pflag.FlagSet }

func (c flagsOnly) Flags() *pflag.FlagSet  { return c.fs }
func (c flagsOnly) OutOrStdout() io.Writer { return io.Discard }
func (c flagsOnly) ErrOrStderr() io.Writer { return io.Discard }

func TestTextLimit(t *testing.T) {
	// A command without --all keeps the complete list.
	assert.Equal(t, 0, TextLimit(flagsOnly{pflag.NewFlagSet("x", pflag.ContinueOnError)}))

	fs := pflag.NewFlagSet("check", pflag.ContinueOnError)
	AddAllFlag(fs)
	cmd := flagsOnly{fs}
	assert.Equal(t, SummaryRows, TextLimit(cmd))
	require.NoError(t, fs.Set(AllFlag, "true"))
	assert.Equal(t, 0, TextLimit(cmd))
}

func TestWriteNotShown(t *testing.T) {
	var b bytes.Buffer
	WriteNotShown(&b, 9587, "finding", "findings")
	assert.Equal(t, "9587 more findings not shown. Add --all to list every one, or --json for the complete report.\n", b.String())
	b.Reset()
	WriteNotShown(&b, 1, "finding", "findings")
	assert.Equal(t, "1 more finding not shown. Add --all to list every one, or --json for the complete report.\n", b.String())
	b.Reset()
	WriteNotShown(&b, 0, "finding", "findings")
	assert.Contains(t, b.String(), "Repeated lines are grouped.")
}
