package progressswitch

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

// childEnv marks the run of this test binary that reports what the switch
// read at start.
const childEnv = "PROGRESSSWITCH_TEST_CHILD"

// The variable is read once, when the process starts, so each case runs this
// test binary again with the environment under test.
func TestNoProgressEnvHidesProgressAtStart(t *testing.T) {
	if os.Getenv(childEnv) != "" {
		if Hidden() {
			os.Exit(3)
		}
		os.Exit(0)
	}
	hiddenIn := func(value string) bool {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestNoProgressEnvHidesProgressAtStart$")
		cmd.Env = append(os.Environ(), childEnv+"=1", NoProgressEnvVar+"="+value)
		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 3 {
			return true
		}
		assert.NoError(t, err)
		return false
	}
	assert.True(t, hiddenIn("1"))
	assert.True(t, hiddenIn("yes"), "any non-empty value hides them")
	assert.False(t, hiddenIn(""), "an empty or unset value leaves them shown")
}
