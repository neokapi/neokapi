// The texts behind a number of a feed entry about the terms or the voice: the
// ones checked for the decision, the ones drafted again, and the ones that wait
// for the reader (GET /:ws/feed/:entry/led-to). Each is shown as it reads now and
// opens in its document.
import type { ReactElement } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import {
  FEED_LED_SHOWS,
  foldFeed,
  type FeedEntry,
  type FeedLedShow,
  type FeedLedText,
} from "@neokapi/bowrain-client";
import { Button, CountToggle, EmptyState, PageHeader, cn } from "@neokapi/ui-primitives";
import { useApi } from "../context/ApiContext";
import { ErrorNotice } from "../errors";
import { FeedCard, type FeedLinkProps } from "./FeedCard";
import { FeedText } from "./FeedText";
import { languageName } from "./labels";
import { FeedTextsShape } from "../components/skeletons";

const PAGE = 50;

const label = (show: FeedLedShow) => {
  switch (show) {
    case "checked":
      return t("Checked", "blocks a decision led to");
    case "drafted":
      return t("Drafted again");
    case "waiting":
      return t("Waiting for you");
  }
};

export interface FeedLedToViewProps {
  workspace: string;
  /** The picked project. Without one the list holds every project the reader may open. */
  projectId?: string;
  entryId: string;
  /** The entry itself, when the feed already holds it. */
  entry?: FeedEntry;
  show: FeedLedShow;
  onShow: (show: FeedLedShow) => void;
  /** Draws the link that opens a text in its document. */
  link: (text: FeedLedText, props: FeedLinkProps) => ReactElement;
  /** Back to Home, whose feed holds the entry. */
  onBack: () => void;
}

export function FeedLedToView({
  workspace,
  projectId,
  entryId,
  entry,
  show,
  onShow,
  link,
  onBack,
}: FeedLedToViewProps) {
  const api = useApi();
  const { locale } = useNeokapi();
  const { data, error, isPending, hasNextPage, fetchNextPage, isFetchingNextPage } =
    useInfiniteQuery({
      queryKey: ["feedLedTo", workspace, projectId ?? "", entryId, show],
      queryFn: ({ pageParam }) =>
        api.getFeedLedTo(workspace, entryId, {
          show,
          project: projectId,
          limit: PAGE,
          offset: pageParam,
        }),
      initialPageParam: 0,
      getNextPageParam: (last, _, offset) =>
        last.items.length > 0 && offset + PAGE < last.total ? offset + PAGE : undefined,
      placeholderData: (previous) => previous,
      retry: false,
    });
  const items = data?.pages.flatMap((p) => p.items) ?? [];
  const { led_to: led, total = 0 } = data?.pages[0] ?? {};
  const [card] = entry ? foldFeed([{ ...entry, led_to: undefined }]) : [];

  let body: ReactElement;
  if (error) {
    body = <ErrorNotice error={error} title={t("These blocks could not be read")} />;
  } else if (isPending) {
    body = <FeedTextsShape />;
  } else if (items.length === 0) {
    body = <EmptyState title={t("No blocks")} />;
  } else {
    body = (
      <>
        <ul className="divide-y divide-border/60 overflow-hidden rounded-xl border bg-card">
          {items.map((text) => (
            <li
              key={`${text.project.id}/${text.place.block}/${text.locale}`}
              className="relative space-y-1 px-4 py-3"
              data-slot="feed-led-text"
            >
              {link(text, {
                className: cn(
                  "block outline-none after:absolute after:inset-0 hover:after:bg-foreground/5",
                  "focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset",
                ),
                children: <FeedText text={text} />,
              })}
              <span className="block truncate text-xs text-muted-foreground">
                {!projectId && <span translate="no">{`${text.project.name} · `}</span>}
                <span translate="no">{text.place.doc}</span>
                {` · ${languageName(text.locale, locale)}`}
              </span>
            </li>
          ))}
        </ul>
        {hasNextPage ? (
          <Button
            variant="ghost"
            size="sm"
            className="w-full text-muted-foreground"
            disabled={isFetchingNextPage}
            onClick={() => void fetchNextPage()}
          >
            {t("Show more")}
          </Button>
        ) : (
          items.length < total && (
            <p className="text-center text-xs text-muted-foreground tabular-nums">
              {t("{listed, number} of {total, number} listed", { listed: items.length, total })}
            </p>
          )
        )}
      </>
    );
  }

  return (
    <div data-slot="feed-led-to-view" className="mx-auto flex w-full max-w-2xl flex-col gap-3">
      <PageHeader
        className="mb-0"
        title={t("What this decision led to")}
        actions={
          <Button size="sm" variant="ghost" onClick={onBack}>
            {t("Back to Home")}
          </Button>
        }
      />
      {card && <FeedCard card={card} showProject={!projectId} />}
      <div role="group" aria-label={t("Show")} className="flex flex-wrap gap-1.5">
        {FEED_LED_SHOWS.map((of) => {
          const count = led && (led[of] ?? 0);
          return (
            <CountToggle
              key={of}
              pressed={of === show}
              count={count}
              disabled={of !== show && !count}
              onPress={() => of !== show && onShow(of)}
            >
              {label(of)}
            </CountToggle>
          );
        })}
      </div>
      {body}
    </div>
  );
}
