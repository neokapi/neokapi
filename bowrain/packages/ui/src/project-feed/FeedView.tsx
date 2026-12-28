// The feed: what changed in the picked project, or in every project the reader
// may open, as a column of cards under a heading per day in the reader's time
// zone. Each card says who did what and shows the texts or the rules it changed.
//
// The server sends counts, names and runs, and every sentence is worded here
// through the catalog (labels.ts). Runs that drafted nothing are left out and
// one actor's changes close together fold into one card (foldFeed). New entries
// arrive through the workspace event stream, which invalidates feedKey(ws).
import { useMemo, useState, type ReactNode } from "react";
import { keepPreviousData, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import {
  foldFeed,
  groupFeedByDay,
  FEED_KINDS,
  type FeedActorKind,
  type FeedEntry,
  type FeedKind,
  type FeedQuery,
} from "@neokapi/bowrain-client";
import {
  Button,
  EmptyState,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  ToggleGroup,
  ToggleGroupItem,
  formatWhen,
} from "@neokapi/ui-primitives";
import { Activity, ListFilter, X } from "../components/icons";
import { useApi } from "../context/ApiContext";
import { ErrorNotice } from "../errors";
import { FeedCard, type FeedLinkTo } from "./FeedCard";
import { actorKindLabel, kindLabel, languageName } from "./labels";
import { FeedShape } from "../components/skeletons";

/** Entries per page. */
const PAGE_SIZE = 30;

/** How the rest of a day's pushes is read: this many at a time, at most so many times. */
const PUSHES = { limit: 100, reads: 10 };

const ACTOR_KINDS: FeedActorKind[] = ["person", "agent", "tool"];

/** The query key prefix of a workspace's feed, whichever projects it is about. */
export function feedKey(workspace: string) {
  return ["feed", workspace] as const;
}

/** What the reader narrowed the feed to. */
interface Filters {
  kinds: FeedKind[];
  actorKind: FeedActorKind | "";
  locale: string;
}

const EVERYTHING: Filters = { kinds: [], actorKind: "", locale: "" };

/** How many filters are on. */
function filtersOn({ kinds, actorKind, locale }: Filters): number {
  return kinds.length + (actorKind ? 1 : 0) + (locale ? 1 : 0);
}

export interface FeedViewProps {
  workspace: string;
  /** The picked project. Without one the feed holds every project the reader may open. */
  projectId?: string;
  /** What the feed is headed with. */
  heading: ReactNode;
  /** The languages to narrow the feed to. */
  languages?: string[];
  /** Draws the links of a card. */
  link?: FeedLinkTo;
  /** The period the feed is narrowed to, as RFC 3339 instants: from `since` up to `until`. */
  since?: string;
  until?: string;
  /** The axis values the entries must sit at, such as `{ brand: "northsea" }`. */
  coordinates?: Record<string, string>;
  /** Drop the period and the axis values, given when the feed is narrowed by them. */
  onClearNarrowing?: () => void;
  /** Stands where nothing changed yet. */
  empty?: ReactNode;
}

function DayHeading({ daysAgo, date }: { daysAgo: number; date: Date }) {
  const { locale } = useNeokapi();
  const label =
    daysAgo <= 0
      ? t("Today")
      : daysAgo === 1
        ? t("Yesterday")
        : formatWhen(date.toISOString(), { uiLocale: locale, timeStyle: "none" }).text;
  return <h3 className="px-1 pt-1 text-[13px] font-medium text-muted-foreground">{label}</h3>;
}

/** The filters, behind one button that says how many are on. */
function FeedFilters({
  filters,
  languages,
  onChange,
}: {
  filters: Filters;
  languages: string[];
  onChange: (next: Filters) => void;
}) {
  const { locale: uiLocale } = useNeokapi();
  const { kinds, actorKind, locale } = filters;
  const on = filtersOn(filters);
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm" data-slot="feed-filter">
          <ListFilter aria-hidden />
          {on > 0
            ? t("{count, plural, one {# filter} other {# filters}}", { count: on })
            : t("Filter")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 gap-3" data-slot="feed-filters">
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          value={kinds}
          onValueChange={(v: string[]) => onChange({ ...filters, kinds: v as FeedKind[] })}
          aria-label={t("Kinds to show")}
          className="flex-wrap justify-start"
        >
          {FEED_KINDS.map((k) => (
            <ToggleGroupItem key={k} value={k} data-slot={`feed-filter-${k}`} className="text-xs">
              {kindLabel(k)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          value={actorKind}
          onValueChange={(v: string) =>
            onChange({ ...filters, actorKind: v as FeedActorKind | "" })
          }
          aria-label={t("Who to show")}
          className="flex-wrap justify-start"
        >
          {ACTOR_KINDS.map((k) => (
            <ToggleGroupItem key={k} value={k} data-slot={`feed-actor-${k}`} className="text-xs">
              {actorKindLabel(k)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {languages.length > 0 && (
          <Select
            value={locale || "all"}
            onValueChange={(v) => onChange({ ...filters, locale: v === "all" ? "" : v })}
          >
            <SelectTrigger size="sm" className="w-full text-xs" aria-label={t("Language")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All languages")}</SelectItem>
              {languages.map((l) => (
                <SelectItem key={l} value={l}>
                  {languageName(l, uiLocale)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        {on > 0 && (
          <Button
            variant="ghost"
            size="sm"
            className="self-start"
            onClick={() => onChange(EVERYTHING)}
          >
            {t("Clear filters")}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  );
}

export function FeedView({
  workspace,
  projectId,
  heading,
  languages = [],
  link,
  since,
  until,
  coordinates,
  onClearNarrowing,
  empty,
}: FeedViewProps) {
  const api = useApi();
  const [filters, setFilters] = useState(EVERYTHING);
  const { kinds, actorKind, locale } = filters;

  const key = [
    ...feedKey(workspace),
    projectId ?? "",
    filters,
    since ?? "",
    until ?? "",
    coordinates ?? {},
  ];
  const query: FeedQuery = {
    project: projectId,
    kinds: kinds.length ? kinds : undefined,
    actorKind: actorKind || undefined,
    locale: locale || undefined,
    since,
    until,
    coordinates: coordinates && Object.keys(coordinates).length ? coordinates : undefined,
  };
  const feed = useInfiniteQuery({
    queryKey: key,
    queryFn: ({ pageParam }) =>
      api.listFeed(workspace, { ...query, limit: PAGE_SIZE, cursor: pageParam || undefined }),
    initialPageParam: "",
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled: !!workspace,
    staleTime: 10_000,
  });

  const loaded = useMemo(() => {
    const seen = new Set<string>();
    return (feed.data?.pages ?? []).flatMap((p) =>
      p.entries.filter((e) => (seen.has(e.id) ? false : (seen.add(e.id), true))),
    );
  }, [feed.data]);

  // The pushes of a day are one card with their sum, and the last day read can hold
  // more of them than the pages so far.
  const pages = feed.data?.pages ?? [];
  const next = pages[pages.length - 1]?.next_cursor;
  const lastDay = useMemo(() => groupFeedByDay(loaded).pop(), [loaded]);
  const pushes = useQuery({
    queryKey: [...key, "pushes", lastDay?.key, next],
    queryFn: async () => {
      const found: FeedEntry[] = [];
      for (let cursor = next, reads = 0; cursor && reads < PUSHES.reads; reads++) {
        const page = await api.listFeed(workspace, {
          ...query,
          kinds: ["push"],
          since: lastDay?.date.toISOString(),
          limit: PUSHES.limit,
          cursor,
        });
        found.push(...page.entries);
        cursor = page.next_cursor;
      }
      return found;
    },
    enabled: !!next && !!lastDay?.entries.some((e) => e.kind === "push"),
    placeholderData: keepPreviousData,
  });

  const days = useMemo(() => {
    const ids = new Set(loaded.map((e) => e.id));
    const rest = (pushes.data ?? []).filter((e) => !ids.has(e.id));
    return groupFeedByDay([...loaded, ...rest])
      .map((day) => ({
        ...day,
        cards: foldFeed(day.entries).filter((card) => ids.has(card.entries[0].id)),
      }))
      .filter((day) => day.cards.length > 0);
  }, [loaded, pushes.data]);

  const narrowed = !!since || !!until || Object.keys(coordinates ?? {}).length > 0;
  const filtered = filtersOn(filters) > 0 || narrowed;

  let body: ReactNode;
  if (feed.isError) {
    body = (
      <ErrorNotice
        error={feed.error}
        title={t("What changed could not be read")}
        hint={t("Retry, or reload the page.")}
      />
    );
  } else if (feed.isLoading) {
    body = <FeedShape />;
  } else if (days.length === 0) {
    body = filtered ? (
      <EmptyState
        icon={<Activity className="mx-auto size-5" />}
        title={t("Nothing matches these filters")}
      />
    ) : (
      (empty ?? (
        <EmptyState
          icon={<Activity className="mx-auto size-5" />}
          title={t("Nothing has changed yet")}
        />
      ))
    );
  } else {
    body = (
      <div data-testid="feed-entries" className="space-y-5 pb-6">
        {days.map((day) => (
          <section key={day.key} data-slot="feed-day" className="space-y-2.5">
            <DayHeading daysAgo={day.daysAgo} date={day.date} />
            {day.cards.map((card) => (
              <FeedCard key={card.key} card={card} showProject={!projectId} link={link} />
            ))}
          </section>
        ))}
        {feed.hasNextPage && (
          <Button
            variant="ghost"
            size="sm"
            data-slot="feed-older"
            className="w-full text-muted-foreground"
            disabled={feed.isFetchingNextPage}
            onClick={() => void feed.fetchNextPage()}
          >
            {t("Show older")}
          </Button>
        )}
      </div>
    );
  }

  return (
    <div data-slot="feed" className="flex w-full min-w-0 flex-col gap-2">
      <div className="flex min-h-8 items-center justify-between gap-2">
        {heading}
        {(days.length > 0 || filtered) && (
          <FeedFilters filters={filters} languages={languages} onChange={setFilters} />
        )}
      </div>
      {narrowed && (
        <NarrowingChips
          since={since}
          until={until}
          coordinates={coordinates ?? {}}
          onClear={onClearNarrowing}
        />
      )}
      {body}
    </div>
  );
}

/** The period and axis values the feed is narrowed to, as one row of chips with a way out. */
function NarrowingChips({
  since,
  until,
  coordinates,
  onClear,
}: {
  since?: string;
  until?: string;
  coordinates: Record<string, string>;
  onClear?: () => void;
}) {
  const { locale } = useNeokapi();
  // The time lens bounds its periods by UTC days, so the chip names them in UTC.
  const day = (iso: string) => {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    try {
      return new Intl.DateTimeFormat(locale || undefined, {
        dateStyle: "medium",
        timeZone: "UTC",
      }).format(d);
    } catch {
      return formatWhen(iso, { uiLocale: locale, timeStyle: "none" }).text;
    }
  };
  // `until` is the next period's first instant; the period ends just before it.
  const last = until ? new Date(new Date(until).getTime() - 1).toISOString() : undefined;
  let period: string | undefined;
  if (since && last) {
    period =
      day(since) === day(last)
        ? day(since)
        : t("{from} to {to}", { from: day(since), to: day(last) });
  } else if (since) {
    period = t("Since {from}", { from: day(since) });
  } else if (last) {
    period = t("Until {to}", { to: day(last) });
  }
  const chip = "inline-flex h-7 items-center rounded-full border bg-muted px-2.5 text-xs";
  return (
    <div className="flex flex-wrap items-center gap-1.5" data-slot="feed-narrowing">
      {period && (
        <span className={chip} data-slot="feed-period">
          {period}
        </span>
      )}
      {Object.entries(coordinates).map(([axis, value]) => (
        <span key={axis} className={chip} data-slot="feed-coordinate" translate="no">
          {axis}: {value}
        </span>
      ))}
      {onClear && (
        <Button variant="ghost" size="sm" className="h-7 gap-1 text-xs" onClick={onClear}>
          <X className="size-3.5" aria-hidden />
          {t("Show everything")}
        </Button>
      )}
    </div>
  );
}
