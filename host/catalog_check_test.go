package host

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// The German "one" still holds the English text, the French holds both forms,
// and nobody has translated Welcome.
const pluralCatalog = `{
  "sourceLanguage" : "en",
  "strings" : {
    "files" : {
      "localizations" : {
        "de" : {
          "variations" : {
            "plural" : {
              "one" : {
                "stringUnit" : {
                  "state" : "new",
                  "value" : "%lld file"
                }
              },
              "other" : {
                "stringUnit" : {
                  "state" : "translated",
                  "value" : "%lld Dateien"
                }
              }
            }
          }
        },
        "en" : {
          "variations" : {
            "plural" : {
              "one" : {
                "stringUnit" : {
                  "state" : "translated",
                  "value" : "%lld file"
                }
              },
              "other" : {
                "stringUnit" : {
                  "state" : "translated",
                  "value" : "%lld files"
                }
              }
            }
          }
        },
        "fr" : {
          "variations" : {
            "plural" : {
              "one" : {
                "stringUnit" : {
                  "state" : "translated",
                  "value" : "%lld fichier"
                }
              },
              "other" : {
                "stringUnit" : {
                  "state" : "translated",
                  "value" : "%lld fichiers"
                }
              }
            }
          }
        }
      }
    },
    "Welcome" : {

    }
  },
  "version" : "1.0"
}
`

// catalogProject is a project whose one file is a string catalog in German and
// French, with target as the target its recipe names.
func catalogProject(t *testing.T, target string) (*App, string) {
	t.Helper()
	item := project.ContentItem{Path: "Localizable.xcstrings", Target: target}
	return changeProject(t, item, map[string]string{"Localizable.xcstrings": pluralCatalog}, func(p *project.KapiProject) {
		p.Defaults.TargetLanguages = []model.LocaleID{"de", "fr"}
	})
}

// A catalog that is its own target holds the original and its translations.
// The original is no translation of itself, and a text that has none in a
// language is not translated there.
func TestCatalogAsItsOwnTarget(t *testing.T) {
	a, recipe := catalogProject(t, "Localizable.xcstrings")
	root := filepath.Dir(recipe)

	out, err := a.computeVerify(sourceShipCommand(t, root), nil)
	require.NoError(t, err)
	checks, ok := gateByName(out, gateChecks)
	require.True(t, ok)
	found := map[string]string{}
	for _, f := range checks.Findings {
		found[f.Locale+" "+f.Block] = f.Rule
	}
	assert.Equal(t, map[string]string{
		"de files/en/one": "qa.target-same-as-source",
		"de Welcome/en":   "qa.empty-target",
		"fr Welcome/en":   "qa.empty-target",
	}, found)

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	rows, err := a.ComputeShipCoverage(t.Context(), proj, root, units, nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, 3, row.Total, "%+v", row)
		assert.Equal(t, 2, row.AtLeast[string(model.TargetStatusTranslated)], "%+v", row)
	}
}

// A check of a catalog reads every language it holds, whether or not the
// recipe names a target for it.
func TestCheckReadsTheLanguagesOfACatalog(t *testing.T) {
	a, recipe := catalogProject(t, "")
	report := checkFiles(t, a, filepath.Dir(recipe), "Localizable.xcstrings")
	require.Len(t, report.Findings, 1, "%+v", report.Findings)
	assert.Equal(t, "qa.target-same-as-source", report.Findings[0].Rule)
	assert.Equal(t, "files/en/one", report.Findings[0].Location.Block)
}
