// The Storybook preview helpers (finding the story that renders an item, its
// URLs and its dictionary) live in @neokapi/editor. What stays here is the
// route this platform serves the story index at.

/**
 * The story index, read through this project's own API rather than from the
 * customer's host.
 *
 * Not a detour: the browser cannot make that fetch. connect-src names 'self'
 * and no list of customer hosts can be added to it, and the host would have to
 * return Access-Control-Allow-Origin, which a static bucket or an internal CDN
 * has no reason to send. The server reads it instead — see
 * bowrain/server/handlers_preview_index.go.
 */
export function storyIndexURL(
  workspaceSlug: string,
  projectId: string,
  stream: string,
  collectionId: string,
): string {
  // Workspace-scoped, like every other collection route (Bowrain AD-011:
  // /:ws/:id/collections/:ref). There is no flat /projects/:id form for these,
  // and asking for one answers 404 — which reads in the interface as the
  // Storybook being unreadable rather than as an address that does not exist.
  return (
    `/api/v1/${encodeURIComponent(workspaceSlug)}/${encodeURIComponent(projectId)}` +
    `/collections/${encodeURIComponent(stream)}/${encodeURIComponent(collectionId)}/preview/index`
  );
}
