// A project's pinned collections on the platform: the shared list-and-detail
// from @neokapi/context-explorer over the project's pinned routes, with what a
// collection can become in its toolbar.
//
// A collection is the team's, so sharing one is sharing its link. Turning one
// into a review batch or an impact preview needs the server to take a set of
// blocks as a scope; neither route does yet, and each button says so.
import { useState } from "react";
import { PinnedCollections, pinnedBlocks } from "@neokapi/context-explorer";
import type { PinnedCollection, RelationSubject } from "@neokapi/context-explorer";
import {
  Button,
  EmptyState,
  LoadingSpinner,
  PageHeader,
  SimpleTooltip,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useAuth } from "../context/AuthContext";
import { useCallerPermissions } from "../hooks/useCallerPermissions";
import { useUserDisplayNames } from "../hooks/useMembersApi";
import { ErrorNotice } from "../errors";
import { usePinned } from "./usePinned";

export interface PinnedSectionProps {
  projectId: string;
  /** The collection to select, when a link names one. */
  selectedId?: string;
  onSelect: (id: string) => void;
  /** Open a pinned node's page in the explorer. */
  onOpen: (ref: RelationSubject) => void;
  /** The address of a collection, for Copy link. */
  linkOf?: (collection: PinnedCollection) => string;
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
}: PinnedSectionProps) {
  const pinned = usePinned(projectId);
  const { user } = useAuth();
  const { can } = useCallerPermissions(projectId);
  const { nameOf } = useUserDisplayNames();

  const canManage = (c: PinnedCollection) =>
    (Boolean(user?.id) && c.created_by === user?.id) || can("manage_project");

  const actions = (c: PinnedCollection) => {
    const blocks = pinnedBlocks(c).length;
    return (
      <>
        <NotYet
          label={t("Start a review batch")}
          reason={
            blocks === 0
              ? t("Pin a block first: a review batch is made of blocks.")
              : t(
                  "The review session takes a collection or a rule, not a set of blocks, so it cannot open these {count, plural, one {# block} other {# blocks}} yet.",
                  { count: blocks },
                )
          }
        />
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
    body = <LoadingSpinner />;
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
