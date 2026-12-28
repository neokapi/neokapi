// A project's pinned collections on the platform: the shared list-and-detail
// from @neokapi/context-explorer over the project's pinned routes, with what a
// collection can become in its toolbar.
//
// A collection is the team's, so sharing one is sharing its link. Start a
// review batch opens the review session on the collection's blocks: each
// pinned block, and the blocks that use each pinned term
// (GET …/context/pinned/:cid/review counts what waits). Impact previews a
// change across collections and takes no block set, so that button says so.
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { PinnedCollections } from "@neokapi/context-explorer";
import type { PinnedCollection, RelationSubject } from "@neokapi/context-explorer";
import { Button, EmptyState, PageHeader, SimpleTooltip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useApi } from "../context/ApiContext";
import { useAuth } from "../context/AuthContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { useCallerPermissions } from "../hooks/useCallerPermissions";
import { useUserDisplayNames } from "../hooks/useMembersApi";
import { ErrorNotice } from "../errors";
import { usePinned } from "./usePinned";
import { PinnedShape } from "../components/skeletons";

export interface PinnedSectionProps {
  projectId: string;
  /** The collection to select, when a link names one. */
  selectedId?: string;
  onSelect: (id: string) => void;
  /** Open a pinned node's page in the explorer. */
  onOpen: (ref: RelationSubject) => void;
  /** The address of a collection, for Copy link. */
  linkOf?: (collection: PinnedCollection) => string;
  /** Open the review session on a collection's blocks. */
  onStartReview?: (collection: PinnedCollection) => void;
}

/** A button the server cannot back yet, with the reason as its tooltip. */
function NotYet({ label, reason }: { label: string; reason: string }) {
  return (
    <SimpleTooltip content={reason}>
      <span>
        <Button size="sm" variant="outline" disabled>
          {label}
        </Button>
      </span>
    </SimpleTooltip>
  );
}

/**
 * Start a review batch: opens the review session on the collection's blocks,
 * with what waits for review among them across the caller's languages.
 */
function StartReview({
  projectId,
  collection,
  onStart,
}: {
  projectId: string;
  collection: PinnedCollection;
  onStart: (collection: PinnedCollection) => void;
}) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const reach = collection.items.filter(
    (i) => i.ref.kind === "block" || i.ref.kind === "concept",
  ).length;
  const batch = useQuery({
    queryKey: ["pinnedReview", ws, projectId, collection.id, collection.items.length],
    queryFn: () => api.getPinnedReview!(ws, projectId, collection.id),
    enabled: reach > 0 && !!ws && !!api.getPinnedReview,
    staleTime: 30_000,
  });
  if (reach === 0) {
    return (
      <NotYet
        label={t("Start a review batch")}
        reason={t("Pin a block or a term first: a review batch is made of blocks.")}
      />
    );
  }
  const waiting = batch.data?.languages.reduce((n, l) => n + l.waiting, 0);
  const notes = batch.data?.scope.notes ?? [];
  const button = (
    <Button
      size="sm"
      variant="outline"
      data-testid="pinned-start-review"
      disabled={waiting === 0}
      onClick={() => onStart(collection)}
    >
      {t("Start a review batch")}
      {waiting !== undefined && (
        <span className="ml-1.5 text-muted-foreground tabular-nums">
          {t("{count, plural, one {# waiting} other {# waiting}}", { count: waiting })}
        </span>
      )}
    </Button>
  );
  const tip =
    waiting === 0
      ? t("Nothing among these blocks is waiting for review.")
      : notes.length > 0
        ? notes.join(" ")
        : undefined;
  return tip ? (
    <SimpleTooltip content={tip}>
      <span>{button}</span>
    </SimpleTooltip>
  ) : (
    button
  );
}

function CopyLink({ href }: { href: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      size="sm"
      variant="ghost"
      onClick={() => {
        void navigator.clipboard?.writeText(href).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 2000);
        });
      }}
    >
      {copied ? t("Link copied") : t("Copy link")}
    </Button>
  );
}

export function PinnedSection({
  projectId,
  selectedId,
  onSelect,
  onOpen,
  linkOf,
  onStartReview,
}: PinnedSectionProps) {
  const pinned = usePinned(projectId);
  const { user } = useAuth();
  const { can } = useCallerPermissions(projectId);
  const { nameOf } = useUserDisplayNames();

  const canManage = (c: PinnedCollection) =>
    (Boolean(user?.id) && c.created_by === user?.id) || can("manage_project");

  const actions = (c: PinnedCollection) => {
    return (
      <>
        {onStartReview && (
          <StartReview projectId={projectId} collection={c} onStart={onStartReview} />
        )}
        <NotYet
          label={t("Preview a change")}
          reason={t(
            "Impact previews a change across the project's collections. It does not take a set of blocks as its scope yet.",
          )}
        />
        {linkOf && <CopyLink href={linkOf(c)} />}
      </>
    );
  };

  let body: React.ReactNode;
  if (!pinned.available) {
    body = <EmptyState title={t("This server keeps no pinned collections")} />;
  } else if (pinned.error) {
    body = (
      <ErrorNotice
        error={pinned.error}
        title={t("The pinned collections could not be read")}
        hint={t("Retry, or reload the page.")}
      />
    );
  } else if (pinned.isLoading || !pinned.collections) {
    body = <PinnedShape />;
  } else {
    body = (
      <div className="min-h-[28rem] flex-1 overflow-hidden rounded-xl border bg-card">
        <PinnedCollections
          collections={pinned.collections}
          selectedId={selectedId}
          onSelect={onSelect}
          onOpen={onOpen}
          onCreate={async (name) => onSelect((await pinned.create(name)).id)}
          onRename={(id, name) => pinned.rename(id, name)}
          onDelete={(id) => pinned.remove(id)}
          onUnpin={(id, ref) => pinned.unpin(id, [ref])}
          canManage={canManage}
          actions={actions}
          memberName={(id) => (id === user?.id && user.name ? user.name : nameOf(id) || id)}
        />
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col gap-3" data-testid="pinned-section">
      <PageHeader className="mb-0" title={t("Pinned")} />
      {body}
    </div>
  );
}
