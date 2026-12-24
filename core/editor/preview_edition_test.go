package editor

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPreviewInEdition(t *testing.T) {
	const doc = `<!DOCTYPE html>
<html><head><style>p > b { color: red }</style></head><body>
<h1 class="x"><kat-block id="u-1">Install &amp; run</kat-block></h1>
<p><kat-block id="u-2">Run <b>the</b> <kat-block id="inner">old</kat-block> installer</kat-block>.</p>
<p><kat-block id="u-3">Not translated</kat-block></p>
<script>if (a < b) { document.querySelector('kat-block') }</script>
</body></html>`

	got := PreviewInEdition(doc, map[string]string{"u-1": "Installer &amp; kjør", "u-2": "Kjør <b>installasjonen</b>"})
	assert.Equal(t, `<!DOCTYPE html>
<html><head><style>p > b { color: red }</style></head><body>
<h1 class="x"><kat-block id="u-1">Installer &amp; kjør</kat-block></h1>
<p><kat-block id="u-2">Kjør <b>installasjonen</b></kat-block>.</p>
<p><kat-block id="u-3">Not translated</kat-block></p>
<script>if (a < b) { document.querySelector('kat-block') }</script>
</body></html>`, got)

	assert.Equal(t, doc, PreviewInEdition(doc, nil))
	assert.Equal(t, doc, PreviewInEdition(doc, map[string]string{"gone": "x"}), "a block the document does not mark changes nothing")
}
