// One feed entry's own feed: everything a push wrote, a review decided on, or
// a context change re-governs, as a list of the nodes navigation names (GET
// /:ws/:id/feed/:entry/touched). A block shows its source and its translation
// in each language, as the page answers them, and each of its texts opens the
// document there. Each item opens its page in the explorer, shows the blocks
// like it, or pins it. A filter narrows the loaded items by kind and by text;
// "Show more" pages the rest from the server.
import { useMemo, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { foldFeed, type FeedEntry } from "@neokapi/bowrain-client";
import {
  KIND_ICON,
  NoteStrip,
  kindLabel,
  lastSegment,
  nodeLabel,
  refString,
} from "@neokapi/context-explorer";
import type {
  FeedTouchedItem,
  NodeKind,
  RelationSubject,
  TextLink,
} from "@neokapi/context-explorer";
import {
  Button,
  EmptyState,
  Input,
  PageHeader,
  ToggleGroup,
  ToggleGroupItem,
  cn,
  uiLocaleTag,
  LinesShape,
} from "@neokapi/ui-primitives";
import { useApi } from "../context/ApiContext";
import { ErrorNotice } from "../errors";
import { PinButton } from "../context-explorer/PinButton";
import { FeedCard } from "./FeedCard";
import { FeedText } from "./FeedText";
import { FeedTextsShape } from "../components/skeletons";

/** Items per page. */
const PAGE = 50;

/** The feed kinds that name what they touched. */
export const TOUCHING_KINDS: ReadonlySet<string> = new Set([
  "push",
  "review_summary",
  "context_change",
]);

export interface FeedTouchedViewProps {
  workspace: string;
  projectId: string;
  stream?: string;
  entryId: string;
  /** The entry itself, when the feed already holds it; drawn as the page's card. */
  entry?: FeedEntry;
  /** Open a node's page in the explorer. */
  onOpenNode: (ref: RelationSubject) => void;
  /** Draws the link to a text in its document. */
  link: TextLink;
  /** Back to Home, whose feed holds the entry. */
  onBack?: () => void;
}

function titleFor(kind: string | undefined): string {
  switch (kind) {
    case "push":
      return t("What this push wrote");
    case "review_summary":
      return t("What was decided in this review");
    case "context_change":
      return t("What this context change touched");
    default:
      return t("What this entry touched");
  }
}

/** The blocks like one block, shown in place under it. */
function MoreLikeThis({
  workspace,
  projectId,
  stream,
  block,
  onOpenNode,
}: {
  workspace: string;
  projectId: string;
  stream?: string;
  block: string;
  onOpenNode: (ref: RelationSubject) => void;
}) {
  const api = useApi();
  const similar = useQuery({
    queryKey: ["feedSimilar", workspace, projectId, stream ?? "", block],
    queryFn: () =>
      api.getContextSimilar!(workspace, projectId, block, "point", { stream, limit: 5 }),
    enabled: !!api.getContextSimilar,
    staleTime: 60_000,
  });
  if (similar.isLoading) return <LinesShape lines={2} className="my-2 border-l pl-2" />;
  if (similar.error) {
    return <p className="px-2 py-1 text-[11px] text-destructive">{similar.error.message}</p>;
  }
  const items = similar.data?.shelf.items ?? [];
  if (items.length === 0) {
    return (
      <p className="px-2 py-1 text-[11px] text-muted-foreground">
        {t("No block like it in the same place.")}
      </p>
    );
  }
  return (
    <ul className="flex flex-col border-l pl-2" data-testid="feed-similar">
      {items.map((item) => (
        <li key={item.ref.id}>
          <button
            type="button"
            className="w-full truncate rounded-md px-2 py-1 text-left text-[13px] hover:bg-muted"
            onClick={() => onOpenNode(item.ref)}
          >
            {nodeLabel(item)}
          </button>
        </li>
      ))}
    </ul>
  );
}

const TO_TEXT = "hover:underline focus-visible:underline";

function TouchedRow({
  item,
  workspace,
  projectId,
  stream,
  onOpenNode,
  link,
}: {
  item: FeedTouchedItem;
  workspace: string;
  projectId: string;
  stream?: string;
  onOpenNode: (ref: RelationSubject) => void;
  link: TextLink;
}) {
  const [similar, setSimilar] = useState(false);
  const Icon = KIND_ICON[item.ref.kind];
  const facts = [
    item.kind,
    item.document && lastSegment(item.document),
    item.collection && item.ref.kind !== "collection" ? item.collection : undefined,
    item.locale,
  ].filter(Boolean);
  const isBlock = item.ref.kind === "block";
  const targets = Object.entries(item.targets ?? {}).sort(([a], [b]) => a.localeCompare(b));
  // A block's label is the key its document marks it with.
  const text = (edition: string | undefined, props: Parameters<TextLink>[1]) =>
    isBlock && item.document ? (
      link({ doc: item.document, block: item.ref.label, edition }, props)
    ) : (
      <span {...props} />
    );
  return (
    <li
      className="flex flex-col gap-1 border-t py-2 first:border-t-0"
      data-slot="feed-touched-item"
    >
      <div className="flex flex-wrap items-start gap-x-2.5 gap-y-1 sm:flex-nowrap">
        {Icon && <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />}
        <div className="flex min-w-0 flex-1 basis-[75%] flex-col gap-0.5 sm:basis-0">
          {item.change
            ? text(item.change.text && item.change.locale, {
                className: "block",
                children: <FeedText text={item.change} />,
              })
            : text(undefined, {
                className: cn("truncate text-sm", isBlock && item.document && TO_TEXT),
                children: nodeLabel(item),
              })}
          {targets.length > 0 && (
            <dl className="flex flex-col gap-0.5" data-slot="feed-touched-targets">
              {targets.map(([locale, target]) => (
                <div key={locale} className="flex min-w-0 gap-2 text-[13px]">
                  <dt className="w-10 shrink-0 font-mono text-[11px] leading-5 text-muted-foreground">
                    {locale}
                  </dt>
                  <dd className="min-w-0 truncate" title={target}>
                    {text(locale, { className: TO_TEXT, children: target })}
                  </dd>
                </div>
              ))}
            </dl>
          )}
          <span className="truncate text-[11px] text-muted-foreground">
            {[kindLabel(item.ref.kind), ...facts].join(" · ")}
          </span>
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          <Button size="sm" variant="ghost" onClick={() => onOpenNode(item.ref)}>
            {isBlock ? t("Open in Explore") : t("Open")}
          </Button>
          {isBlock && (
            <Button
              size="sm"
              variant="ghost"
              aria-expanded={similar}
              onClick={() => setSimilar((v) => !v)}
            >
              {t("More like this")}
            </Button>
          )}
          <PinButton projectId={projectId} target={item.ref} compact />
        </div>
      </div>
      {similar && isBlock && (
        <div className="pl-6">
          <MoreLikeThis
            workspace={workspace}
            projectId={projectId}
            stream={stream}
            block={item.ref.id}
            onOpenNode={onOpenNode}
          />
        </div>
      )}
    </li>
  );
}

export function FeedTouchedView({
  workspace,
  projectId,
  stream,
  entryId,
  entry,
  onOpenNode,
  link,
  onBack,
}: FeedTouchedViewProps) {
  const api = useApi();
  const [kind, setKind] = useState<NodeKind | "">("");
  const [text, setText] = useState("");

  const touched = useInfiniteQuery({
    queryKey: ["feedTouched", workspace, projectId, entryId],
    queryFn: ({ pageParam }) =>
      api.getFeedTouched!(workspace, projectId, entryId, { limit: PAGE, offset: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + p.items.length, 0);
      return loaded < last.total && last.items.length > 0 ? loaded : undefined;
    },
    enabled: !!workspace && !!projectId && !!entryId && !!api.getFeedTouched,
  });

  const first = touched.data?.pages[0];
  const items = useMemo(() => (touched.data?.pages ?? []).flatMap((p) => p.items), [touched.data]);
  const kinds = useMemo(() => [...new Set(items.map((i) => i.ref.kind))], [items]);
  const needle = text.trim().toLowerCase();
  const shown = items.filter(
    (i) =>
      (!kind || i.ref.kind === kind) &&
      (!needle ||
        nodeLabel(i).toLowerCase().includes(needle) ||
        Object.values(i.targets ?? {}).some((x) => x.toLowerCase().includes(needle)) ||
        (i.document ?? "").toLowerCase().includes(needle)),
  );
  // The list holds the texts of a push.
  const [card] = entry
    ? foldFeed([entry.kind === "push" ? { ...entry, texts: undefined } : entry])
    : [];

  let body: React.ReactNode;
  if (!api.getFeedTouched) {
    body = <EmptyState title={t("This server cannot list what a feed entry touched")} />;
  } else if (touched.isError) {
    body = (
      <ErrorNotice
        error={touched.error}
        title={t("What this entry touched could not be read")}
        hint={t("Retry, or reload the page.")}
      />
    );
  } else if (touched.isLoading) {
    body = <FeedTextsShape />;
  } else if (items.length === 0) {
    body = (
      <EmptyState
        className="mx-auto w-full max-w-md"
        title={t("This entry has no blocks, terms or collections")}
      />
    );
  } else {
    body = (
      <>
        <ul className="rounded-xl border bg-card px-3" data-testid="feed-touched">
          {shown.map((item) => (
            <TouchedRow
              key={refString(item.ref)}
              item={item}
              workspace={workspace}
              projectId={projectId}
              stream={stream}
              onOpenNode={onOpenNode}
              link={link}
            />
          ))}
          {shown.length === 0 && (
            <li className="py-3 text-sm text-muted-foreground">
              {t("Nothing loaded matches these filters.")}
            </li>
          )}
        </ul>
        {touched.hasNextPage && (
          <Button
            variant="ghost"
            size="sm"
            className="w-full text-muted-foreground"
            disabled={touched.isFetchingNextPage}
            onClick={() => void touched.fetchNextPage()}
          >
            {t("Show more")}
          </Button>
        )}
      </>
    );
  }

  return (
    <div data-slot="feed-touched-view" className="mx-auto flex w-full max-w-2xl flex-col gap-3">
      <PageHeader
        className="mb-0"
        title={titleFor(first?.kind ?? entry?.kind)}
        subtitle={
          first ? first.total.toLocaleString(uiLocaleTag()) + (first.floor ? "+" : "") : undefined
        }
        actions={
          <div className="flex items-center gap-2">
            {onBack && (
              <Button size="sm" variant="ghost" onClick={onBack}>
                {t("Back to Home")}
              </Button>
            )}
          </div>
        }
      />
      {card && <FeedCard card={card} />}
      {first && <NoteStrip notes={first.notes} className="mb-0" />}
      {items.length > 0 && (
        <div className="flex flex-wrap items-center gap-2" data-slot="feed-touched-filters">
          {kinds.length > 1 && (
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              value={kind}
              onValueChange={(v: string) => setKind(v as NodeKind | "")}
              aria-label={t("Kinds to show")}
            >
              {kinds.map((k) => (
                <ToggleGroupItem key={k} value={k} className="text-xs">
                  {kindLabel(k)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          )}
          <Input
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={t("Filter by text or file")}
            aria-label={t("Filter by text or file")}
            className="h-7 w-56 text-xs"
          />
        </div>
      )}
      {body}
    </div>
  );
}
