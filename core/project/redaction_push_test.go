package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// One policy that is on, wherever kapi.yaml declares it, refuses the push. The
// rules file is never read, so a policy that names none that exists refuses
// too. A declaration that is off refuses nothing.
func TestRefuseRedactedPush(t *testing.T) {
	const on = "{enabled: true, rules: no-such-file.yaml}"
	for _, tc := range []struct{ name, recipe, at string }{
		{name: "no policy", recipe: "collections: [{path: a.json}]"},
		{name: "off", recipe: "defaults: {redaction: {enabled: false}}\ncollections: [{path: a.json, redaction: {enabled: false}}]"},
		{name: "defaults", recipe: "defaults: {redaction: " + on + "}", at: "defaults.redaction"},
		{name: "collection", recipe: "collections: [{path: a.json}, {name: legal, redaction: " + on + ", content: [{path: b.json}]}]", at: "collections[1].redaction"},
		{name: "item", recipe: "collections: [{name: legal, content: [{path: a.json}, {path: b.json, redaction: " + on + "}]}]", at: "collections[0].content[1].redaction"},
		{name: "defaults on, every collection off", recipe: "defaults: {redaction: " + on + "}\ncollections: [{path: a.json, redaction: {enabled: false}}]", at: "defaults.redaction"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p KapiProject
			require.NoError(t, yaml.Unmarshal([]byte(tc.recipe), &p))
			err := p.RefuseRedactedPush()
			if tc.at == "" {
				require.NoError(t, err)
				return
			}
			var refused *RedactedPushError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, tc.at, refused.At)
			assert.Contains(t, err.Error(), "nothing was sent")
		})
	}
	require.NoError(t, (*KapiProject)(nil).RefuseRedactedPush())
}
