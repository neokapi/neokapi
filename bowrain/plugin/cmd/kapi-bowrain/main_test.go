package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// These tests reach host, which gives this test binary a data root of its own
// under the temporary directory. It is removed once they have run, and the
// tests run without the kapi variables a developer's shell may export (see
// devenvtest).
func TestMain(m *testing.M) {
	// A request that states no actor belongs to a named person.
	host.ActAsTestPerson()
	devenvtest.Main(m, host.RemoveTestDataDir)
}

// kapi starts this binary for `kapi up` and passes its stderr on, so what a
// person has to choose is printed here.
func TestPrintFailure(t *testing.T) {
	both := fmt.Errorf("push after local run: %w", &connector.BothChangedError{Conflicts: []connector.ContextConflict{{
		Kind: connector.ConflictTerm, ID: "c-1", Name: "save", Fields: []connector.ConflictField{{
			Field: "definition", Yours: connector.ConflictVersion{Entry: "0wsv3m38zd"}, Theirs: connector.ConflictVersion{Entry: "0wsv3p9c2t"},
		}},
	}}})
	failed := func(t *testing.T, err error, args ...string) string {
		t.Helper()
		cmd := &cobra.Command{Use: "up"}
		output.AddFlags(cmd.Flags())
		require.NoError(t, cmd.ParseFlags(args))
		file, ferr := os.Create(filepath.Join(t.TempDir(), "stderr"))
		require.NoError(t, ferr)
		stderr := os.Stderr
		os.Stderr = file
		cmd.SetErr(file)
		printFailure(cmd, err)
		os.Stderr = stderr
		require.NoError(t, file.Close())
		said, rerr := os.ReadFile(file.Name())
		require.NoError(t, rerr)
		return string(said)
	}

	text := failed(t, both)
	assert.Contains(t, text, "Keep yours:   kapi context review --choose 0wsv3m38zd\n")
	assert.Contains(t, text, "Keep theirs:  kapi context review --choose 0wsv3p9c2t\nError: push after local run: nothing was sent")
	assert.Contains(t, failed(t, both, "--json"), `"code": "both_changed"`)
	assert.Equal(t, "Error: no server\n", failed(t, errors.New("no server")))
	assert.Equal(t, "Error: The trial of this workspace has ended.\n", failed(t, fmt.Errorf("push: push init: %w", readOnlyAnswer(t))))
	assert.Empty(t, failed(t, &exec.ExitError{}), "the command that failed has said why")
}
