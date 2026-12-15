package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	mttools "github.com/neokapi/neokapi/core/mt/tools"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// htmlMTAPI stands in for a third-party MT API that handles HTML: it
// translates the text between tags and keeps the tags.
type htmlMTAPI struct {
	mu   sync.Mutex
	seen []string
}

var htmlMTTag = regexp.MustCompile(`<[^<>]+>`)

func (api *htmlMTAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	api.mu.Lock()
	api.seen = append(api.seen, req.Text)
	api.mu.Unlock()

	var out strings.Builder
	last := 0
	for _, loc := range htmlMTTag.FindAllStringIndex(req.Text, -1) {
		out.WriteString(strings.ToUpper(req.Text[last:loc[0]]))
		out.WriteString(req.Text[loc[0]:loc[1]])
		last = loc[1]
	}
	out.WriteString(strings.ToUpper(req.Text[last:]))
	_ = json.NewEncoder(w).Encode(map[string]string{"translation": out.String()})
}

// httpMT is the plugin-side client of htmlMTAPI.
type httpMT struct{ url string }

func (p *httpMT) Name() mtprovider.ProviderID { return "test-html-mt" }
func (p *httpMT) Close() error                { return nil }

func (p *httpMT) Translate(ctx context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
	body, err := json.Marshal(map[string]string{"text": req.Source, "target_lang": string(req.TargetLocale)})
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mt api: %s", resp.Status)
	}
	var out struct {
		Translation string `json:"translation"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &mtprovider.TranslateResponse{Translation: out.Translation}, nil
}

// jsxCatalog is a catalog as @neokapi/i18n-react extracts it from a React
// app: variables, components that close themselves, wrapping elements and a
// rendered node.
const jsxCatalog = `{
  "schemaVersion": "1.0",
  "kind": "kapi-bundle",
  "generator": {"id": "@neokapi/i18n-react", "version": "1.2.3"},
  "project": {"id": "app", "sourceLocale": "en"},
  "documents": [{
    "id": "src/Inbox.tsx",
    "documentType": "jsx",
    "path": "src/Inbox.tsx",
    "blocks": [
      {"id": "src/Inbox.tsx:12:1", "translatable": true, "type": "jsx:element", "source": [
        {"text": "You have "},
        {"ph": {"id": "1", "type": "jsx:var", "subType": "number", "data": "{count}", "equiv": "count"}},
        {"text": " new "},
        {"pcOpen": {"id": "2", "type": "jsx:element", "subType": "strong", "data": "<strong>", "equiv": "=m0"}},
        {"text": "messages"},
        {"pcClose": {"id": "2", "type": "jsx:element", "subType": "strong", "data": "</strong>", "equiv": "=m0"}}
      ]},
      {"id": "src/Inbox.tsx:20:1", "translatable": true, "type": "jsx:element", "source": [
        {"ph": {"id": "1", "type": "jsx:element", "subType": "MailIcon", "data": "<MailIcon />", "equiv": "=m0"}},
        {"text": " Signed in as "},
        {"ph": {"id": "2", "type": "jsx:var", "subType": "string", "data": "{user.name}", "equiv": "user.name"}},
        {"text": " on "},
        {"ph": {"id": "3", "type": "jsx:node", "subType": "ReactNode", "data": "{date}", "equiv": "date"}}
      ]}
    ]
  }]
}
`

// kapi translate with a machine-translation provider on a JSX catalog: the
// provider sees tags and text only, and every variable, component and element
// comes back where the source has it.
func TestTranslate_JSXCatalogThroughAnHTMLMTProvider(t *testing.T) {
	api := &htmlMTAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)

	// The framework ships no MT engine; a plugin registers one, as this does.
	const provider = "test-html-mt"
	saved := mttools.Providers
	mttools.Providers = append(slices.Clone(saved), mttools.Provider{ID: provider, Label: "Test HTML MT"})
	t.Cleanup(func() { mttools.Providers = saved })
	mtprovider.RegisterConfigFactory(provider, func(mtprovider.MTConfig) mtprovider.MTProvider {
		return &httpMT{url: srv.URL}
	})

	dir := t.TempDir()
	in := filepath.Join(dir, "Inbox.kbf.json")
	require.NoError(t, os.WriteFile(in, []byte(jsxCatalog), 0o644))
	out := filepath.Join(dir, "out")

	// The run reads no recipe: the repository's own would be found from here.
	t.Setenv("KAPI_NO_PROJECT", "1")
	cmd, _ := newTestRoot(t)
	log, err := runCLI(t, cmd, "translate", in, "--target-lang", "nb",
		"--provider", provider, "--api-key", "test", "-o", out)
	require.NoError(t, err, log)

	require.NotEmpty(t, api.seen, "the provider was called")
	for _, sent := range api.seen {
		assert.NotContains(t, sent, "{", "a template field or variable reached the provider: %s", sent)
		for _, name := range []string{"count", "user.name", "date", "MailIcon", "strong"} {
			assert.NotContains(t, sent, name, "a code's content reached the provider: %s", sent)
		}
	}

	written, err := os.ReadFile(filepath.Join(out, "Inbox.kbf.json"))
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{
		"src/Inbox.tsx:12:1": {"YOU HAVE ", "ph {count}", " NEW ", "pcOpen <strong>", "MESSAGES", "pcClose </strong>"},
		"src/Inbox.tsx:20:1": {"ph <MailIcon />", " SIGNED IN AS ", "ph {user.name}", " ON ", "ph {date}"},
	}, editionRuns(t, written, "nb"), "%s", written)
}

// editionRuns reads each block's edition for one language from a written
// catalog, as "kind data" for a code and as the text for a text run.
func editionRuns(t *testing.T, catalog []byte, lang string) map[string][]string {
	t.Helper()
	var cat struct {
		Documents []struct {
			Blocks []struct {
				ID       string `json:"id"`
				Editions map[string]struct {
					Runs []map[string]json.RawMessage `json:"runs"`
				} `json:"editions"`
			} `json:"blocks"`
		} `json:"documents"`
	}
	require.NoError(t, json.Unmarshal(catalog, &cat))
	got := map[string][]string{}
	for _, doc := range cat.Documents {
		for _, b := range doc.Blocks {
			for _, r := range b.Editions[lang].Runs {
				for kind, v := range r {
					switch kind {
					case "text":
						var s string
						require.NoError(t, json.Unmarshal(v, &s))
						got[b.ID] = append(got[b.ID], s)
					case "ph", "pcOpen", "pcClose":
						var code struct {
							Data string `json:"data"`
						}
						require.NoError(t, json.Unmarshal(v, &code))
						got[b.ID] = append(got[b.ID], kind+" "+code.Data)
					}
				}
			}
		}
	}
	return got
}
