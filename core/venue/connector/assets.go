package connector

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/termtext"
)

// mediaNames is what a person calls each kind of media, in the order it is told.
var mediaNames = []struct {
	kind model.MediaKind
	name string
}{
	{model.KindPicture, "pictures"},
	{model.KindVideo, "video"},
	{model.KindSound, "sound"},
	{"", "other media"},
}

// WriteFirstAssets says once per checkout that a push sends the media inside the files
// (the Office formats are the ones whose media it reads),
// which kinds this one sent, and how to keep them out (PushResult.AssetsFirst).
func WriteFirstAssets(w io.Writer, kinds []string) {
	var names []string
	for _, m := range mediaNames {
		if slices.Contains(kinds, string(m.kind)) {
			names = append(names, m.name)
		}
	}
	if len(names) == 0 {
		return
	}
	list := names[0]
	if n := len(names); n > 1 {
		list = strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	fmt.Fprintf(w, "This is the first push from this checkout that sends the %s inside your Word and PowerPoint files.\n", list)
	fmt.Fprintln(w, "To keep them out, set `assets: {enabled: false}` in kapi.yaml.")
}

// WriteAssetsTooLarge names the media that stayed out for its size
// (PushResult.AssetsTooLarge).
func WriteAssetsTooLarge(w io.Writer, names []string) {
	if len(names) == 0 {
		return
	}
	const shown = 5
	fmt.Fprintf(w, "Left out %d media file(s) over the size limit in kapi.yaml:\n", len(names))
	for _, name := range names[:min(len(names), shown)] {
		fmt.Fprintf(w, "  %s\n", termtext.Plain(name, unwrittenFileLimit))
	}
	if n := len(names) - shown; n > 0 {
		fmt.Fprintf(w, "  and %d more\n", n)
	}
}
