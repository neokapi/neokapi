import { useQuery } from "@tanstack/react-query";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";

/**
 * What the project knows about a translation at a place: the rules and terms
 * that hold for it, what the content memory has, and how it was made. The
 * original has none of its own.
 */
export function useTextKnowledge(
  projectId: string,
  stream: string,
  at: PlaceText,
  /** Asks for it. What was asked before is given either way. */
  wanted = true,
) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const block = at.unit.id ?? at.ref.block;
  const { locale } = at;
  return useQuery({
    queryKey: ["review-context", ws, projectId, stream, block, locale, at.text.rev],
    queryFn: () => api.getReviewContext(ws, projectId, at.ref.doc, block, locale ?? "", stream),
    enabled: wanted && at.ref.edition !== undefined && !!locale && !at.unit.fixed,
    staleTime: 30_000,
    retry: false,
  });
}
