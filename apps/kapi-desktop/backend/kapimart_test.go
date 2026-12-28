package backend

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// kapiMartLanguages are the target languages in the sample's kapi.yaml.
var kapiMartLanguages = []string{"de", "fr", "ja", "nb", "ar"}

// TestKapiMart is what the app shows for the KapiMart sample after a store sync.
// The parts share one project, because the sync of the sample takes longer than
// the rest of each part: about 25 seconds with the race detector.
func TestKapiMart(t *testing.T) {
	app, recipe, tabID := openKapiMart(t)
	t.Run("overview before the sync", func(t *testing.T) { overviewOfKapiMartBeforeSync(t, app, tabID) })
	staysAsShipped := kapiMartStaysAsShipped(t, app, filepath.Dir(recipe), tabID)

	synced, err := app.SyncProjectStore(tabID)
	require.NoError(t, err)
	require.True(t, synced.Extracted)

	t.Run("files and review list as shipped", func(t *testing.T) { staysAsShipped(t, synced) })
	t.Run("share view", func(t *testing.T) { shareViewOfKapiMart(t, app, tabID) })
	t.Run("blocks of an html file", func(t *testing.T) {
		readsAsTheCheckAndTheChangeService(t, app, tabID, "src/en/email-templates.html")
	})
	t.Run("reader file", func(t *testing.T) { readerFileOfKapiMart(t, app, tabID) })
	// It records suggestions in the project, so it is the last part.
	t.Run("overview", func(t *testing.T) { overviewOfKapiMart(t, app, recipe, tabID) })
}
