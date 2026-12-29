import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEditorApi } from "./useEditorApi";
import { useWorkspace } from "../context/WorkspaceContext";
import type {
  CreateSourceProposalRequest,
  SourceProposal,
  SourceProposalDecision,
} from "../types/api";

// react-query hooks for back-to-source review (RV-F). The list drives the source
// owner's review surface; the mutations create and decide proposals, invalidating
// the surface (and the translation under review, which changes when a source is
// approved and every locale re-drafts).

const proposalsKey = (ws: string, projectId: string) => ["source-proposals", ws, projectId];

/** Open source-change proposals for a project. */
export function useSourceProposals(projectId: string, enabled = true) {
  const api = useEditorApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  return useQuery({
    queryKey: proposalsKey(ws, projectId),
    queryFn: () => api.listSourceProposals(projectId),
    enabled: enabled && !!ws && !!projectId,
    staleTime: 5_000,
  });
}

/** The block a proposal is about, whose codes its wordings hold. */
export function useProposalBlock(projectId: string, proposal?: SourceProposal) {
  const api = useEditorApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  return useQuery({
    // A proposal that has become out of date is about another text now.
    queryKey: [...proposalsKey(ws, projectId), "block", proposal?.id, proposal?.outdated],
    queryFn: () => api.getBlock(projectId, proposal!.block_id),
    enabled: !!ws && !!proposal,
    retry: false,
  });
}

/** Create a source-change proposal from the review session. */
export function useCreateSourceProposal(projectId: string) {
  const api = useEditorApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (req: Omit<CreateSourceProposalRequest, "stream">) =>
      api.createSourceProposal(projectId, req),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: proposalsKey(ws, projectId) });
    },
  });
}

/** Approve, reject or close an open source proposal (approval re-drafts every locale). */
export function useDecideSourceProposal(projectId: string) {
  const api = useEditorApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: {
      proposalId: string;
      decision: SourceProposalDecision;
      reason?: string;
      /** For a proposed approval: the revision of the source the reviewer read. */
      sourceRevision?: string;
    }) => api.decideSourceProposal(projectId, v.proposalId, v.decision, v.reason, v.sourceRevision),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: proposalsKey(ws, projectId) });
      // Approving a source change rewrites the source and demotes every
      // locale's translation, so a translation on screen is read again.
      void qc.invalidateQueries({ queryKey: ["review-translation"] });
    },
  });
}
