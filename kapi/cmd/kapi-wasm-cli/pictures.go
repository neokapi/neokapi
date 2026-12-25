//go:build js && wasm

package main

import (
	"context"
	"errors"
	"syscall/js"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/projection"
)

// pagePictures says where a page that draws root shows the pictures of the
// document, as a passage does (passage.Picture), by the id of the block each stands
// at. The ones before the first block are under "". A page leaves out some blocks,
// such as the alternative text of a picture on a slide: a picture at one of those
// stands below the block before it, with that text as its own.
func pagePictures(parts []*model.Part, root *projection.RenderNode) map[string][]passage.Picture {
	drawn := map[string]bool{}
	var visit func(n *projection.RenderNode)
	visit = func(n *projection.RenderNode) {
		drawn[n.BlockID] = true
		for _, c := range n.Children {
			visit(c)
		}
	}
	if root != nil {
		visit(root)
	}

	out := map[string][]passage.Picture{}
	last := "" // the block drawn last
	at := passage.Block{Block: &model.Block{}}
	add := func() {
		// A passage.Block has an ID of its own, for a source that hands one out.
		id := at.Block.ID
		pictures := passage.PicturesAt(at)
		if id != "" && !drawn[id] {
			id = last
			for i := range pictures {
				p := &pictures[i]
				p.At, p.Code, p.Row, p.Column, p.Captioned = model.PictureBelow, "", 0, 0, false
			}
		}
		if len(pictures) > 0 {
			out[id] = append(out[id], pictures...)
		}
		last = id
	}
	for _, p := range parts {
		if p == nil {
			continue
		}
		switch r := p.Resource.(type) {
		case *model.Block:
			add()
			at = passage.Block{Block: r}
		case *model.Media:
			if pic, ok := r.Picture(); ok {
				at.Pictures = append(at.Pictures, pic)
			}
		}
	}
	add()
	return out
}

// labPicture reads a picture the file at a path holds, by the id pagePictures
// gives it, through the change service (host.App.Picture): from the file's own
// bytes alone, and only one that a surface may draw (core/picture). It returns a
// Promise of {ok, type, data}, with the picture as a Uint8Array, or of {ok:
// false, error, code}, where the code is the change contract's.
func labPicture(_ js.Value, args []js.Value) any {
	return goPromise(func() (any, error) {
		if len(args) < 2 || args[0].Type() != js.TypeString || args[1].Type() != js.TypeString {
			return errorResult("labPicture expects a path and the id of a picture"), nil
		}
		engineMu.Lock()
		defer engineMu.Unlock()
		if err := ensureApp(); err != nil {
			return nil, err
		}
		img, err := app.Picture(context.Background(), "", args[0].String(), args[1].String())
		if err != nil {
			answer := errorResult(err.Error())
			if e, ok := errors.AsType[*change.Error](err); ok {
				answer["code"] = string(e.Code)
			}
			return answer, nil
		}
		data := js.Global().Get("Uint8Array").New(len(img.Data))
		js.CopyBytesToJS(data, img.Data)
		return map[string]any{"ok": true, "type": img.Type, "data": data}, nil
	})
}
