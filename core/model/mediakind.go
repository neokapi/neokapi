package model

import "strings"

// MediaKind is what somebody does with a medium: look at it, watch it or hear it. It
// is empty for a medium of another kind, or of one nobody knows.
type MediaKind string

const (
	KindPicture MediaKind = "picture"
	KindVideo   MediaKind = "video"
	KindSound   MediaKind = "sound"
)

// MediaKindOf is the kind of a media type, such as "video/mp4".
func MediaKindOf(mime string) MediaKind {
	top, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mime)), "/")
	switch top {
	case "image":
		return KindPicture
	case "video":
		return KindVideo
	case "audio":
		return KindSound
	}
	return ""
}
