// The Changes section (AD-021): the workspace's change-sets grouped by lifecycle
// status, each opening on the page where it is decided. A change-set arrives
// from a governed edit in Concepts or Review, or from `kapi push`.
import { useMemo, useState } from "react";
import {
  Card,
  CardContent,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
} from "@neokapi/ui-primitives";
import { GitPullRequest } from "../../components/icons";
import type { ChangeSet, ChangeSetStatus } from "../../types/brand-graph";
import { CHANGE_SET_STATUSES } from "../../types/brand-graph";
import { useChangesetCounts, useChangesets } from "../../hooks/useChangesetsApi";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import { ContextHub } from "../shell/ContextHub";
import {
  ChangeSetStatusBadge,
  changeSetStatusLabel,
  EmptyState,
  formatRelative,
} from "../shell/atoms";

const ALL = "all";

// Active statuses lead; terminal states trail.
const GROUP_ORDER: ChangeSetStatus[] = [
  "draft",
  "in_review",
  "approved",
  "merged",
  "abandoned",
  "superseded",
];

export interface ChangesViewProps {
  onOpenChangeset: (changesetId: string) => void;
}

export function ChangesView({ onOpenChangeset }: ChangesViewProps) {
  const [filter, setFilter] = useState<string>(ALL);
  const { nameOf } = useUserDisplayNames();

  const { data: changesets, isLoading } = useChangesets(
    filter === ALL ? undefined : (filter as ChangeSetStatus),
  );
  // Bucket totals for the whole workspace, counted in SQL. A group header
  // reading the length of the list it was handed would say "3" whenever the
  // status filter had cut the other buckets away.
  const { data: counts } = useChangesetCounts();

  const groups = useMemo(() => {
    const map = new Map<ChangeSetStatus, ChangeSet[]>();
    for (const cs of changesets ?? []) {
      const arr = map.get(cs.status) ?? [];
      arr.push(cs);
      map.set(cs.status, arr);
    }
    return GROUP_ORDER.map((status) => ({ status, items: map.get(status) ?? [] })).filter(
      (g) => g.items.length > 0,
    );
  }, [changesets]);

  return (
    <ContextHub
      title="Changes"
      description="Governed edits to concepts and terms. Each one shows what it does to stored content, and a reviewer decides it."
      width="wide"
      toolbar={
        <Select value={filter} onValueChange={setFilter}>
          <SelectTrigger className="w-44" size="sm">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>All statuses</SelectItem>
            {CHANGE_SET_STATUSES.map((s) => (
              <SelectItem key={s} value={s}>
                {changeSetStatusLabel(s)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      }
    >
      {isLoading ? (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-28 w-full" />
          ))}
        </div>
      ) : groups.length === 0 ? (
        <EmptyState
          icon={<GitPullRequest />}
          title="No changes yet"
          description="A governed edit in Concepts or Review, such as banning a term or changing a preferred one, waits here for a decision."
        />
      ) : (
        <div className="space-y-6">
          {groups.map((group) => (
            <section key={group.status} className="space-y-2">
              <div className="flex items-center gap-2">
                <ChangeSetStatusBadge status={group.status} />
                <span className="text-xs text-muted-foreground">
                  {counts?.by_status?.[group.status] ?? group.items.length}
                </span>
              </div>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                {group.items.map((cs) => (
                  <ChangeCard
                    key={cs.id}
                    changeset={cs}
                    authorName={nameOf(cs.created_by)}
                    onOpen={() => onOpenChangeset(cs.id)}
                  />
                ))}
              </div>
            </section>
          ))}
        </div>
      )}
    </ContextHub>
  );
}

function ChangeCard({
  changeset,
  authorName,
  onOpen,
}: {
  changeset: ChangeSet;
  authorName: string;
  onOpen: () => void;
}) {
  return (
    <Card
      className="cursor-pointer transition-colors hover:border-primary/40 hover:bg-muted/30"
      onClick={onOpen}
    >
      <CardContent className="space-y-2 p-4">
        <div className="flex items-start justify-between gap-2">
          <h3 className="min-w-0 truncate font-medium text-foreground">{changeset.name}</h3>
        </div>
        {changeset.description && (
          <p className="line-clamp-2 text-sm text-muted-foreground">{changeset.description}</p>
        )}
        <div className="flex items-center gap-2 pt-1 text-xs text-muted-foreground">
          <span>{authorName}</span>
          <span aria-hidden>·</span>
          <span>updated {formatRelative(changeset.updated_at)}</span>
        </div>
      </CardContent>
    </Card>
  );
}
