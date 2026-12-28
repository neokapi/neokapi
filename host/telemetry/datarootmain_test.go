package telemetry

import (
	"testing"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/devenvtest"
)

// TestMain removes the directories of this test binary when its tests have run:
// they include the settings file of the whole computer that some tests write.
func TestMain(m *testing.M) { devenvtest.Main(m, dataroot.RemoveTestDir) }
