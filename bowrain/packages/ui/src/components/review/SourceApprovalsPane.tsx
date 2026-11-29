import { useState } from "react";
import {
  Button,
  ListDetail,
  ListDetailItem,
  ListDetailList,
  ListDetailPane,
  ListDetailToolbar,
  When,
} from "@neokapi/ui-primitives";
import { Check, X } from "../icons";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import type { SourceProposal } from "../../types/api";

export interface SourceApprovalsPaneProps {
  /** The open proposed approvals (kind `approve`). */
  approvals: SourceProposal[];
  /** The proposal whose decision is in flight. */
  pendingId?: string | null;
  onDecide: (p: SourceProposal, decision: "approve" | "reject") => void;
}

/** The last segment of a path; the full path is the tooltip. */
function lastSegment(path: string): string {
  const i = path.lastIndexOf("/");
  return i >= 0 ? path.slice(i + 1) : path;
}

/**
 * SourceApprovalsPane lists the source approvals a push sent for review: one
 * row per proposal with the source text as its primary line and the proposer,
 * file and age on the meta line. The detail pane names the push that carried
 * the approval and holds the two actions, decline and accept. Accepting
 * approves the source at the revision the proposal names; the server refuses it
 * when the source has changed since.
 */
export function SourceApprovalsPane({ approvals, pendingId, onDecide }: SourceApprovalsPaneProps) {
  const [selectedId, setSelectedId] = useState<string | null>(approvals[0]?.id ?? null);
  const { nameOf } = useUserDisplayNames();
  const selected = approvals.find((p) => p.id === selectedId) ?? approvals[0];

  return (
    <div className="h-80" data-testid="source-approvals">
      <ListDetail
        listWidth={280}
        list={
          <ListDetailList
            selectedId={selected?.id}
            onSelect={setSelectedId}
            aria-label="Source approvals"
          >
            {approvals.map((p) => (
              <ListDetailItem key={p.id} id={p.id} data-testid="source-approval-item">
                <span className="flex min-w-0 flex-col">
                  <span className="truncate">{p.original_source}</span>
                  <span className="truncate text-xs text-muted-foreground">
                    {nameOf(p.finder_user)}
                    {p.item_name && (
                      <>
                        {" · "}
                        <span title={p.item_name}>{lastSegment(p.item_name)}</span>
                      </>
                    )}
                    {" · "}
                    <When iso={p.updated_at} relative />
                  </span>
                </span>
              </ListDetailItem>
            ))}
          </ListDetailList>
        }
        detail={
          selected ? (
            <ListDetailPane
              data-testid="source-approval-detail"
              toolbar={
                <ListDetailToolbar
                  title="Source approval"
                  actions={
                    <span className="flex items-center gap-6">
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={pendingId === selected.id}
                        onClick={() => onDecide(selected, "reject")}
                        data-testid="source-approval-decline"
                      >
                        <X className="mr-1 h-4 w-4" /> Decline
                      </Button>
                      <Button
                        size="sm"
                        variant="success"
                        disabled={pendingId === selected.id}
                        onClick={() => onDecide(selected, "approve")}
                        data-testid="source-approval-accept"
                      >
                        <Check className="mr-1 h-4 w-4" /> Accept
                      </Button>
                    </span>
                  }
                />
              }
            >
              <div className="space-y-3 p-4 text-sm">
                <p>{selected.original_source}</p>
                <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs text-muted-foreground">
                  <dt>Proposed by</dt>
                  <dd className="text-foreground">{nameOf(selected.finder_user)}</dd>
                  {selected.item_name && (
                    <>
                      <dt>File</dt>
                      <dd className="truncate text-foreground" title={selected.item_name}>
                        {selected.item_name}
                      </dd>
                    </>
                  )}
                  <dt>Push</dt>
                  <dd
                    className="truncate font-mono text-foreground"
                    data-testid="source-approval-push"
                  >
                    {selected.push_job_id || "unknown"}
                  </dd>
                  <dt>Wording</dt>
                  <dd className="text-foreground">
                    {selected.wrote_source ? "written in the same push" : "already on the platform"}
                  </dd>
                </dl>
              </div>
            </ListDetailPane>
          ) : null
        }
      />
    </div>
  );
}
