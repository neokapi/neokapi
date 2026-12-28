package client

// Error codes a refused push answers with, in the `code` field of the error
// body beside the sentence in `error`. The server and this client both read
// them. Push init asks every check below before anything is uploaded; push
// commit asks the stream checks again, and only it compares the upload.
const (
	// PushContentModelNewerCode answers, with status 409, a push from a kapi
	// whose content model is older than the one the stream holds. `push
	// --force` carries past it.
	PushContentModelNewerCode = "content_model_newer"
	// PushSourceLanguageCode answers, with status 409, a push whose recipe
	// names a source language other than the project's.
	PushSourceLanguageCode = "source_language_mismatch"
	// PushPreviewTargetCode answers a preview push to a stream that cannot
	// take it: main, a branch stream, the overlay of another origin, or any
	// stream on a server that keeps no overlays. It also answers a preview
	// whose origin is incomplete. The status is 400 for a refusal that
	// depends on the request alone and 409 for one that depends on the
	// stream the server holds.
	PushPreviewTargetCode = "preview_target"
	// PushOverlayNeedsPreviewCode answers, with status 409, an ordinary push
	// to an overlay stream, which takes only a preview push.
	PushOverlayNeedsPreviewCode = "overlay_needs_preview"
	// PushPreviewContentOnlyCode answers, with status 400, a preview push
	// commit that carries more than content, such as terminology edits.
	PushPreviewContentOnlyCode = "preview_content_only"
	// PushUploadCommittedCode answers, with status 409, a push commit whose
	// upload was already committed with other content. The earlier push stays
	// as it is, and the content of this commit is not stored.
	PushUploadCommittedCode = "upload_already_committed"
)
