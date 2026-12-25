package source

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// The ledger has an entry that nobody can read. A pull stops there and names the file.
// It must not take the entry for no decision, because it would then record an older
// approval from the server over a rejection made here. It changes no record.
func TestAPullStopsAtADecisionItCannotRead(t *testing.T) {
	const file = "locales/en.json"
	for _, scope := range []string{file, reconcile.DocumentKeyFor(file)} {
		for _, verdict := range []string{venue.ReviewStateRejected, venue.ReviewStateApproved} {
			t.Run(scope+"/"+verdict, func(t *testing.T) {
				devenvtest.DataRoot(t)
				root := t.TempDir()
				proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
					Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
					Collections: []coreproj.Collection{{Path: file, Target: "locales/{lang}.json", Format: &coreproj.FormatSpec{Name: "json"}}},
				})
				require.NoError(t, err)
				require.NoError(t, os.MkdirAll(filepath.Join(root, "locales"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(`{"about":"About","greeting":"Hello","thanks":"Thanks"}`), 0o644))
				reg := registry.NewFormatRegistry()
				formats.RegisterAll(reg)
				a := &host.App{}
				defer a.Shutdown()
				c := mustLocalConnector(t, a, proj, reg)

				st, err := a.OpenProjectState(t.Context(), root)
				require.NoError(t, err)
				for _, unit := range []string{"about", "greeting", "thanks"} {
					held := approvedGreeting()
					held.Scope, held.Unit, held.Decision.ReviewState = scope, unit, verdict
					require.NoError(t, st.Put(t.Context(), held))
				}
				db, err := a.ProjectDB(t.Context(), root)
				require.NoError(t, err)
				_, err = db.Raw().ExecContext(t.Context(), `UPDATE unit_decision SET payload = '{' WHERE unit = 'greeting'`)
				require.NoError(t, err)
				records := func() []string {
					t.Helper()
					var out []string
					for _, q := range []string{`SELECT scope || ' ' || unit || ' ' || payload || ' ' || recorded_at FROM unit_decision ORDER BY 1`, `SELECT scope || ' ' || unit || ' ' || revision || ' ' || entry FROM unit_view ORDER BY 1`} {
						rows, err := db.Raw().QueryContext(t.Context(), q)
						require.NoError(t, err)
						for rows.Next() {
							var line string
							require.NoError(t, rows.Scan(&line))
							out = append(out, line)
						}
						require.NoError(t, rows.Err())
						require.NoError(t, rows.Close())
					}
					return out
				}
				before := records()

				var pulled []venue.UnitDecision
				for _, unit := range []string{"about", "greeting", "thanks"} {
					pulled = append(pulled, venue.UnitDecision{
						ItemName: file, Unit: unit, Variant: "fr",
						Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
						Revision: "r:other", Basis: "r:source-" + unit,
						DecidedBy: "reviewer@example.com", DecidedAt: "2026-12-02T09:00:00Z", Updated: "2026-12-02T09:00:00Z",
					})
				}
				_, _, err = c.recordPulled(t.Context(), pulled)
				require.ErrorContains(t, err, file)
				assert.Equal(t, before, records())

				u, ok, err := st.Held(t.Context(), state.Key{Scope: scope, Unit: "greeting", Variant: model.Variant("fr")})
				require.Error(t, err)
				assert.False(t, ok)
				assert.Empty(t, u)
			})
		}
	}
}
