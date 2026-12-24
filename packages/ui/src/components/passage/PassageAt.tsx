import {
  PASSAGE_MARK_KINDS,
  type ChangeError,
  type Passage,
  type PassageAddress,
  type PassageMarkKind,
  type PassageRequest,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { FileX2, SearchX, SquareArrowOutUpRight } from "lucide-react";
import * as React from "react";
import { Button } from "../ui/button";
import { ErrorNotice } from "../ui/error-notice";
import { Skeleton } from "../ui/skeleton";
import { growPassage, markPassage, type PassageSide } from "./grow";
import { PassageView, type PassageViewProps } from "./PassageView";
import { addTableHeads, tablesWithoutHeads } from "./tables";

/** Reads a passage from whoever holds the content. It rejects with a `PassageRefused` for a place that is not there. */
export type PassageRead = (request: PassageRequest) => Promise<Passage>;

/** A place the holder of the content refused to read, in the change contract's terms. */
export class PassageRefused extends Error {
  readonly refusal: ChangeError;
  constructor(refusal: ChangeError) {
    super(refusal.message);
    this.name = "PassageRefused";
    this.refusal = refusal;
  }
}

/** How many units to ask for to find the headings of a table. */
const HEAD_ROWS = 40;

/**
 * How long the reader stays on a place before its marks are gathered after its
 * text. Moving through a list passes many places, and gathering the marks of
 * one can mean checking its whole document.
 */
const REST_MS = 250;

export interface PassageAtProps extends Omit<
  PassageViewProps,
  "passage" | "onShowMore" | "loadingMore"
> {
  /** The place, as whoever recorded it gives its address. */
  at: PassageAddress;
  /**
   * Reads a passage. A new function reads the place again and keeps the text on
   * screen until the answer is here, so a host passes a stable one and replaces
   * it when the content has changed.
   */
  read: PassageRead;
  /** The kinds of mark to gather. Every kind when left out. */
  marks?: readonly PassageMarkKind[];
  /**
   * Shows the text first, and asks for its marks when the reader has stayed on
   * the place for a moment. A checkout finds its marks by checking the document,
   * which takes longer than reading it. One place at a time is asked for its
   * marks, and never one the reader has left.
   */
  textFirst?: boolean;
}

type State =
  | { status: "reading" }
  | { status: "read"; passage: Passage }
  | { status: "refused"; refusal: ChangeError }
  | { status: "failed"; error: unknown };

/**
 * A place in its document, read and drawn: `PassageView` for a screen that
 * holds an address and not yet the passage. It reads the text around the place,
 * reads more when the reader asks for it, and says when the place is gone.
 */
export function PassageAt({
  at,
  read,
  marks,
  textFirst = false,
  onOpenDocument,
  className,
  ...view
}: PassageAtProps): React.ReactElement {
  // The address and the kinds are often built afresh on each render, so the
  // reading follows what they say and not the objects.
  const asked = JSON.stringify([at, marks ?? null]);
  const [answer, setAnswer] = React.useState<{ asked: string; state: State }>({
    asked,
    state: { status: "reading" },
  });
  const [again, setAgain] = React.useState(0);
  const [loadingMore, setLoadingMore] = React.useState<Partial<Record<PassageSide, boolean>>>({});
  const [moreError, setMoreError] = React.useState<unknown>(null);
  // The place whose text is on screen. Reading it again brings text and marks
  // together, so the marks do not go and come back.
  const onScreen = React.useRef<string | null>(null);
  onScreen.current = answer.state.status === "read" ? answer.asked : null;
  // Answers to a place the reader has left are dropped, and nothing more is
  // asked for it.
  const turn = React.useRef(0);
  // The marks being gathered after the text, for this place or an earlier one.
  const marking = React.useRef<Promise<unknown>>(Promise.resolve());

  const request = React.useCallback(
    (over: Partial<PassageRequest>): PassageRequest => {
      const [ref, kinds] = JSON.parse(asked) as [PassageAddress, PassageMarkKind[] | null];
      return { ref, ...(kinds ? { marks: kinds } : {}), ...over };
    },
    [asked],
  );

  React.useEffect(() => {
    const mine = ++turn.current;
    const settle = (state: State) => {
      if (turn.current === mine) setAnswer({ asked, state });
    };
    setLoadingMore({});
    setMoreError(null);
    const change = (to: (passage: Passage) => Passage) => {
      if (turn.current !== mine) return;
      setAnswer((now) =>
        now.asked === asked && now.state.status === "read"
          ? { asked, state: { status: "read", passage: to(now.state.passage) } }
          : now,
      );
    };
    const bare = textFirst && onScreen.current !== asked;
    const noMarks = bare ? { marks: [] } : {};
    let timer: ReturnType<typeof setTimeout> | undefined;
    const rested = new Promise((resolve) => (timer = setTimeout(resolve, REST_MS)));
    void (async () => {
      let passage: Passage;
      try {
        passage = await read(request({ extent: "container", ...noMarks }));
      } catch (error) {
        settle(
          error instanceof PassageRefused
            ? { status: "refused", refusal: error.refusal }
            : { status: "failed", error },
        );
        return;
      }
      if (turn.current !== mine) return;
      settle({ status: "read", passage });
      // A cell from the middle of a long table means little without the
      // heading of its column. The text is worth reading while that is asked
      // for, and stays as it is when the headings cannot be read.
      const readHeads = (over: Partial<PassageRequest>) =>
        tablesWithoutHeads(passage).map((table) =>
          read(request({ ref: table, extent: "document", limit: HEAD_ROWS, ...over })).then(
            (start) => change((now) => addTableHeads(now, start)),
            () => {},
          ),
        );
      void readHeads(noMarks);
      if (!bare) return;
      await Promise.all([rested, marking.current]);
      if (turn.current !== mine) return;
      const marks = read(request({ extent: "container" })).then(
        (marked) => change((now) => markPassage(now, marked)),
        () =>
          change((now) => ({
            ...now,
            unread: (request({}).marks ?? PASSAGE_MARK_KINDS).map((kind) => ({
              kind,
              why: "failed",
            })),
          })),
      );
      marking.current = Promise.all([marks, ...readHeads({})]);
    })();
    return () => {
      turn.current++;
      clearTimeout(timer);
    };
  }, [asked, read, request, textFirst, again]);

  const state = answer.asked === asked ? answer.state : ({ status: "reading" } as const);

  const showMore = (side: PassageSide, cursor: string) => {
    const mine = turn.current;
    setLoadingMore((now) => ({ ...now, [side]: true }));
    setMoreError(null);
    read(request({ cursor }))
      .then((page) => {
        if (turn.current !== mine) return;
        setAnswer((now) =>
          now.state.status === "read"
            ? {
                ...now,
                state: { status: "read", passage: growPassage(now.state.passage, page, side) },
              }
            : now,
        );
      })
      .catch((error: unknown) => {
        if (turn.current !== mine) return;
        // The block the cursor continues from has gone, so the text on screen
        // is out of date. Reading the place again brings it up to date.
        if (error instanceof PassageRefused && error.refusal.code === "stale") {
          setAgain((n) => n + 1);
        } else {
          setMoreError(error);
        }
      })
      .finally(() => {
        if (turn.current === mine) setLoadingMore((now) => ({ ...now, [side]: false }));
      });
  };

  switch (state.status) {
    case "reading":
      return <Reading className={className} />;
    case "refused":
      return (
        <Gone
          at={at}
          refusal={state.refusal}
          {...(onOpenDocument ? { onOpenDocument } : {})}
          {...(className ? { className } : {})}
        />
      );
    case "failed":
      return (
        <ErrorNotice
          className={className}
          title={t("The text could not be read")}
          error={state.error}
          actions={
            <Button
              variant="outline"
              size="xs"
              onClick={() => {
                setAnswer({ asked, state: { status: "reading" } });
                setAgain((n) => n + 1);
              }}
            >
              {t("Try again")}
            </Button>
          }
        />
      );
    case "read":
      return (
        <div className={className}>
          <PassageView
            {...view}
            passage={state.passage}
            loadingMore={loadingMore}
            onShowMore={showMore}
            {...(onOpenDocument ? { onOpenDocument } : {})}
          />
          {moreError !== null && (
            <ErrorNotice
              className="mt-2"
              title={t("More of the document could not be read")}
              error={moreError}
            />
          )}
        </div>
      );
  }
}

/** The shape of a paragraph while its text is on the way. */
function Reading({ className }: { className?: string }): React.ReactElement {
  return (
    <div className={className} role="status" data-passage-reading="">
      <span className="sr-only">{t("Reading the text")}</span>
      <div aria-hidden className="flex flex-col gap-2.5 py-1">
        <Skeleton className="h-4 w-2/5" />
        <Skeleton className="mt-2 h-3.5 w-full" />
        <Skeleton className="h-3.5 w-11/12" />
        <Skeleton className="h-3.5 w-3/5" />
      </div>
    </div>
  );
}

/** What is left of a place whose text is gone: what it said, and the document where there is one. */
function Gone({
  at,
  refusal,
  onOpenDocument,
  className,
}: {
  at: PassageAddress;
  refusal: ChangeError;
  onOpenDocument?: (ref: PassageAddress) => void;
  className?: string;
}): React.ReactElement {
  const noDocument = refusal.field === "doc";
  const Icon = noDocument ? FileX2 : SearchX;
  return (
    <div className={className} role="status" data-passage-gone={refusal.field ?? refusal.code}>
      <div className="flex items-start gap-2 rounded-md border border-dashed border-border p-3 text-sm">
        <Icon aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <div className="flex min-w-0 flex-col items-start gap-1.5">
          <p>{goneSentence(at, refusal)}</p>
          {at.words && (
            <p className="text-muted-foreground" translate="no">
              “{at.words}”
            </p>
          )}
          {!noDocument && onOpenDocument && (
            <Button
              variant="outline"
              size="xs"
              onClick={() => onOpenDocument({ doc: at.doc } as PassageAddress)}
            >
              <SquareArrowOutUpRight aria-hidden />
              {t("Open the document")}
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}

function goneSentence(at: PassageAddress, refusal: ChangeError): string {
  const doc = at.doc.split("/").pop() ?? at.doc;
  if (refusal.code !== "not_found") return refusal.message;
  switch (refusal.field) {
    case "doc":
      return t("{doc} is no longer in the project.", { doc });
    case "block":
      return t("{doc} no longer holds this text.", { doc });
    case "edition":
      return t("{doc} is not written in this language.", { doc });
    default:
      return refusal.message;
  }
}
