package editor

import (
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// BuildPreview generates a preview HTML string for the given parts.
// If the reader implements format.PreviewBuilder, delegates to it;
// otherwise uses the generic fallback.
//
// Each <kat-block> marker carries its block's durable key
// (convergence.BlockKey), the key a venue stores as the block's source id.
// A surface holding a stored block finds it in the document under that key.
// The key is read when the preview is built, so a caller builds it after the
// blocks' keys are resolved.
func BuildPreview(parts []*model.Part, reader format.DataFormatReader) string {
	parts = markedByKey(parts)
	if pb, ok := reader.(format.PreviewBuilder); ok {
		return pb.BuildPreview(parts)
	}
	return BuildGenericPreview(parts)
}

// markedByKey returns parts with each block carrying its durable key as its
// ID, the field every preview builder writes into a marker. A block whose key
// differs from its ID is copied, so the caller's blocks keep their IDs.
func markedByKey(parts []*model.Part) []*model.Part {
	out := parts
	copied := false
	for i, pt := range parts {
		if pt == nil {
			continue
		}
		b, ok := pt.Resource.(*model.Block)
		if !ok || b == nil {
			continue
		}
		key := convergence.BlockKey(b)
		if key == b.ID {
			continue
		}
		if !copied {
			out = append([]*model.Part(nil), parts...)
			copied = true
		}
		marked := *b
		marked.ID = key
		part := *pt
		part.Resource = &marked
		out[i] = &part
	}
	return out
}

// PreviewBoilerplateStart returns the standard HTML preamble for preview documents.
// Exported for use by format reader PreviewBuilder implementations.
func PreviewBoilerplateStart() string {
	return `<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<style>
  /* The document scrolls itself. A host that instead grows the frame to the
     content height and scrolls its own page (the inline visual editor) sends
     kat-fit-height to suppress this, so only that host gets the clipped
     document it actually wants. Hiding it by default is what left a long file
     unreadable in the preview panel: a fixed-height frame, and no way to reach
     past the first screen of it. */
  html, body { overflow: auto; }
  html.kat-fit, html.kat-fit body { overflow: hidden; }
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif; line-height: 1.6; padding: 16px; color: #1a1a2e; }
  kat-block { border-radius: 2px; display: inline; }
  .kat-wrapper { cursor: pointer; position: relative; border-radius: 6px; padding: 6px 8px; margin: -6px -8px; transition: background-color 0.15s; }
  .kat-wrapper:hover:not(.kat-active-line) { background-color: rgba(59,130,246,0.04); }
  @keyframes kat-fade-in { from { opacity: 0 } to { opacity: 1 } }
  .kat-active-line { position: relative; background: rgba(59,130,246,0.08); border-radius: 6px; padding: 6px 8px; margin: -6px -8px; animation: kat-fade-in 0.15s ease; }
  .kat-active-line::before { content: ''; position: absolute; left: 0; top: 0; bottom: 0; width: 4px; background: #3b82f6; border-radius: 2px 0 0 2px; }
  kat-block.kat-presence { outline-offset: 2px; }
  .kat-presence-label { position: absolute; top: -18px; left: 0; font-size: 10px; padding: 1px 4px; border-radius: 3px; color: white; pointer-events: none; white-space: nowrap; z-index: 10; }
  code { background: #e2e8f0; padding: 1px 5px; border-radius: 4px; font-size: 0.9em; font-family: ui-monospace, monospace; }
  #kat-editor-spacer { transition: height 0.15s ease-out; }
</style>
</head>
<body>
`
}

// PreviewBoilerplateEnd returns the standard HTML closing for preview documents.
// Exported for use by format reader PreviewBuilder implementations.
//
// Security: The kat-update-block handler uses textContent by default. It uses
// innerHTML only for trusted, server-generated preview HTML (the reader's
// BuildPreview output). The iframe is sandboxed (sandbox="allow-scripts")
// with no access to the parent origin's cookies or storage.
func PreviewBoilerplateEnd() string {
	return previewScript
}

// previewScript is the standard JavaScript for preview iframe communication.
// Kept as a package-level constant to avoid repeating inline.
const previewScript = `
<script>
  document.querySelectorAll('kat-block').forEach(el => {
    const w = el.closest('p,div,li,h1,h2,h3,h4,h5,h6,td,th,blockquote') || el.parentElement;
    if (w) w.classList.add('kat-wrapper');
  });
  document.addEventListener('click', (e) => {
    e.preventDefault();
    let b = e.target.closest ? e.target.closest('kat-block') : null;
    if (!b) { const w = e.target.closest ? e.target.closest('.kat-wrapper') : null; if (w) b = w.querySelector('kat-block'); }
    if (b) window.parent.postMessage({ type: 'kat-block-click', blockId: b.id }, '*');
  });

  function reportContentHeight() {
    window.parent.postMessage({ type: 'kat-content-height', height: document.body.scrollHeight }, '*');
  }
  new ResizeObserver(reportContentHeight).observe(document.body);
  reportContentHeight();

  window.addEventListener('message', (e) => {
    if (e.data?.type === 'kat-select-block') {
      document.querySelector('.kat-selected')?.classList.remove('kat-selected');
      document.querySelector('.kat-active-line')?.classList.remove('kat-active-line');
      const el = document.getElementById(e.data.blockId);
      if (el) {
        el.classList.add('kat-selected');
        const wrapper = el.closest('p,div,li,h1,h2,h3,h4,h5,h6,td,th,blockquote') || el;
        wrapper.classList.add('kat-active-line');
        if (e.data.reveal) el.scrollIntoView({ block: 'center' });
      }
    }
    if (e.data?.type === 'kat-update-block') {
      const el = document.getElementById(e.data.blockId);
      if (el) {
        // textContent is used for plain text updates. Server-generated preview
        // HTML is trusted and rendered via innerHTML in the sandboxed iframe.
        if (e.data.html) el.innerHTML = e.data.html;
        else el.textContent = e.data.text || '';
      }
    }
    if (e.data?.type === 'kat-insert-spacer') {
      var old = document.getElementById('kat-editor-spacer');
      if (old) old.remove();
      var el = document.getElementById(e.data.blockId);
      if (el) {
        var ancestor = el.closest('p,div,li,h1,h2,h3,h4,h5,h6,td,th,blockquote') || el;
        var spacer = document.createElement('div');
        spacer.id = 'kat-editor-spacer';
        spacer.style.height = e.data.height + 'px';
        ancestor.parentNode.insertBefore(spacer, ancestor.nextSibling);
        var rect = spacer.getBoundingClientRect();
        var scrollY = window.pageYOffset || document.documentElement.scrollTop;
        reportContentHeight();
        window.parent.postMessage({ type: 'kat-spacer-position', y: rect.top + scrollY, contentHeight: document.body.scrollHeight }, '*');
      }
    }
    if (e.data?.type === 'kat-fit-height') {
      document.documentElement.classList.toggle('kat-fit', !!e.data.fit);
    }
    if (e.data?.type === 'kat-remove-spacer') {
      var old = document.getElementById('kat-editor-spacer');
      if (old) old.remove();
      reportContentHeight();
    }
    if (e.data?.type === 'kat-set-presence') {
      document.querySelectorAll('.kat-presence').forEach(el => {
        el.classList.remove('kat-presence');
        el.style.outline = '';
        el.style.outlineOffset = '';
        el.style.position = '';
      });
      document.querySelectorAll('.kat-presence-label').forEach(el => el.remove());
      (e.data.users || []).forEach(u => {
        const el = document.getElementById(u.blockId);
        if (el) {
          el.classList.add('kat-presence');
          el.style.outline = '2px solid ' + u.color;
          el.style.outlineOffset = '2px';
          el.style.position = 'relative';
          const label = document.createElement('span');
          label.className = 'kat-presence-label';
          label.style.backgroundColor = u.color;
          label.textContent = u.name;
          el.appendChild(label);
        }
      });
    }
  });
  window.parent.postMessage({ type: 'kat-iframe-ready' }, '*');
</script>
</body>
</html>`
