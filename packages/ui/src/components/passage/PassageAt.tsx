import {
  PASSAGE_MARK_KINDS,
  type ChangeError,
  type Passage,
  type PassageAddress,
  type PassageExtent,
  type PassageMarkKind,
  type PassageOnly,
  type PassageRequest,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { FileX2, SearchX, SquareArrowOutUpRight } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { ErrorNotice } from "../ui/error-notice";
import { Skeleton } from "../ui/skeleton";
import { growPassage, markPassage, placeAt, reach, type PassageSide } from "./grow";
import { nothingFound } from "./Narrow";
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
  /**
   * How much to read: the text around the place, or the document it is in, a
   * page at a time. In a document, going to another place that is on screen
   * reads nothing.
   */
  extent?: PassageExtent;
  /**
   * What to narrow a document to. The words in it are content, and they go to
   * `read` alone. The text on screen stays until the narrowed one is here.
   */
  only?: PassageOnly | undefined;
  /** Told what is read, each time it is read. */
  onRead?: (passage: Passage) => void;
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

/** What was asked for, and how far it has come. */
interface Answer {
  asked: string;
  /** What it was asked with beside the place, which another place can share. */
  how: string;
  /** What it was asked of: the text on screen until it is narrowed. */
  of: string;
  state: State;
}

type State =
  | { status: "reading" }
  | {
      status: "read";
      passage: Passage;
      /** The text asked for has gone, and this is the document from its start. */
      lost?: true;
    }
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
  extent = "container",
  only,
  onRead,
  textFirst = false,
  onOpenDocument,
  className,
  ...view
}: PassageAtProps): React.ReactElement {
  // The address and the kinds are often built afresh on each render, so the
  // reading follows what they say and not the objects.
  const asked = JSON.stringify([at, marks ?? null, extent, only ?? null]);
  const how = JSON.stringify([marks ?? null, extent, only ?? null]);
  const of = JSON.stringify([at.doc, at.edition ?? "", marks ?? null, extent]);
  const [answer, setAnswer] = React.useState<Answer>({
    asked,
    how,
    of,
    state: { status: "reading" },
  });
  const held = answer.state.status === "read" ? answer.state.passage : undefined;
  // Another place in the document on screen: the text is here already. It is one
  // object for as long as it stays, because the host is told of each new one.
  const elsewhere = answer.asked !== asked && answer.how === how;
  const moved = React.useMemo(() => {
    if (!held || !elsewhere) return undefined;
    const [to] = JSON.parse(asked) as [PassageAddress];
    return placeAt(held, to);
  }, [held, elsewhere, asked]);
  const [again, setAgain] = React.useState(0);
  const [loadingMore, setLoadingMore] = React.useState<Partial<Record<PassageSide, boolean>>>({});
  const [moreError, setMoreError] = React.useState<unknown>(null);
  // What is on screen. Reading it again brings text and marks together, so the
  // marks do not go and come back.
  const onScreen = React.useRef<{ asked: string; held?: Passage; moved?: Passage }>({ asked });
  onScreen.current = { asked: answer.asked, held, moved };
  const reader = React.useRef(read);
  // Answers to a place the reader has left are dropped, and nothing more is
  // asked for it.
  const turn = React.useRef(0);
  // What was asked for when its text turned out to be gone. From then on the
  // document is read without it.
  const lost = React.useRef<string>(undefined);
  // The reading that will replace the text on screen, while it is under way.
  const replacing = React.useRef<Promise<Passage | undefined>>(undefined);
  // The marks being gathered after the text, for this place or an earlier one.
  const marking = React.useRef<Promise<unknown>>(Promise.resolve());

  const request = React.useCallback(
    (over: Partial<PassageRequest>): PassageRequest => {
      const [ref, kinds, , only] = JSON.parse(asked) as [
        PassageAddress,
        PassageMarkKind[] | null,
        PassageExtent,
        PassageOnly | null,
      ];
      const { block: _block, words: _words, occurrence: _occurrence, ...document } = ref;
      return {
        ref: lost.current === asked ? document : ref,
        ...(kinds ? { marks: kinds } : {}),
        ...(only ? { only } : {}),
        ...over,
      };
    },
    [asked],
  );

  React.useEffect(
    () => () => {
      turn.current++;
    },
    [],
  );

  React.useEffect(() => {
    const now = onScreen.current;
    if (now.moved && reader.current === read) {
      const { moved } = now;
      setAnswer(({ state }) => {
        // More of the document may have come since it was drawn.
        const passage = state.status === "read" ? placeAt(state.passage, moved.ref) : undefined;
        return { asked, how, of, state: { status: "read", passage: passage ?? moved } };
      });
      return;
    }
    reader.current = read;
    const mine = ++turn.current;
    const settle = (state: State) => {
      if (turn.current === mine) setAnswer({ asked, how, of, state });
    };
    // The reader can have gone on in the document since it was read.
    const before = now.asked === asked ? now.held : now.moved;
    setLoadingMore({});
    setMoreError(null);
    const change = (to: (passage: Passage) => Passage) => {
      if (turn.current !== mine) return;
      setAnswer((now) => {
        if (now.state.status !== "read") return now;
        // The reader may have gone on to another place in the document.
        const passage = to(now.state.passage);
        return {
          ...now,
          state: { ...now.state, passage: placeAt(passage, now.state.passage.ref) ?? passage },
        };
      });
    };
    const bare = textFirst && !before;
    const noMarks = bare ? { marks: [] } : {};
    const rested = new Promise((resolve) => setTimeout(resolve, REST_MS));
    lost.current = undefined;
    const reading = (async () => {
      const passage = await read(request({ extent, ...noMarks })).catch((error: unknown) => {
        // Who follows a link to a text of a document wants the document too.
        if (turn.current !== mine || extent !== "document" || !isGoneText(error)) throw error;
        lost.current = asked;
        return read(request({ extent, ...noMarks }));
      });
      return before && extent === "document"
        ? readAsFar(passage, reach(before), (cursor) => read(request({ cursor })))
        : passage;
    })();
    const replaced = reading.catch(() => undefined);
    replacing.current = replaced;
    void replaced.then(() => {
      if (replacing.current === replaced) replacing.current = undefined;
    });
    void (async () => {
      let passage: Passage;
      try {
        passage = await reading;
      } catch (error) {
        settle(
          error instanceof PassageRefused
            ? { status: "refused", refusal: error.refusal }
            : { status: "failed", error },
        );
        return;
      }
      if (turn.current !== mine) return;
      settle({ status: "read", passage, ...(lost.current === asked && { lost: true }) });
      // A cell from the middle of a long table means little without the
      // heading of its column. The text is worth reading while that is asked
      // for, and stays as it is when the headings cannot be read.
      const readHeads = (over: Partial<PassageRequest>) =>
        tablesWithoutHeads(passage).map((table) => {
          const { only: _only, ...whole } = request({
            ref: table,
            extent: "document",
            limit: HEAD_ROWS,
            ...over,
          });
          return read(whole).then(
            (start) => change((now) => addTableHeads(now, start)),
            () => {},
          );
        });
      void readHeads(noMarks);
      if (!bare) return;
      await Promise.all([rested, marking.current]);
      if (turn.current !== mine) return;
      const marks = read(request({ extent })).then(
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
  }, [asked, how, of, extent, read, request, textFirst, again]);

  // The same document with more or fewer of its texts is on the way.
  const narrowed = !moved && answer.asked !== asked && answer.how !== how && answer.of === of;
  const state: State = moved
    ? { status: "read", passage: moved }
    : answer.asked === asked || narrowed
      ? answer.state
      : { status: "reading" };
  const passage = state.status === "read" ? state.passage : undefined;
  React.useEffect(() => {
    if (passage) onRead?.(passage);
    // A new function is not told again what it can see on screen.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [passage]);

  const showMore = (side: PassageSide, cursor: string) => {
    const mine = turn.current;
    setLoadingMore((now) => ({ ...now, [side]: true }));
    setMoreError(null);
    const page = (from: string | undefined) =>
      from && turn.current === mine ? read(request({ cursor: from })) : undefined;
    // A page continues the text it is added to, so it is asked for once that
    // text is there.
    const text = replacing.current;
    Promise.resolve(text ? text.then((passage) => page(passage?.[side])) : page(cursor))
      .then((page) => {
        if (!page || turn.current !== mine) return;
        setAnswer((now) =>
          now.state.status === "read"
            ? {
                ...now,
                state: { ...now.state, passage: growPassage(now.state.passage, page, side) },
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
        // What a reader of a host throws can quote the request.
        <div className={className} data-sensitive="">
          <ErrorNotice
            title={t("The text could not be read")}
            error={state.error}
            actions={
              <Button
                variant="outline"
                size="xs"
                onClick={() => {
                  setAnswer({ asked, how, of, state: { status: "reading" } });
                  setAgain((n) => n + 1);
                }}
              >
                {t("Try again")}
              </Button>
            }
          />
        </div>
      );
    case "read":
      if (state.passage.only && state.passage.units.length === 0) {
        return (
          <p role="status" className={cn("py-3 text-sm text-muted-foreground", className)}>
            {nothingFound(state.passage.only)}
          </p>
        );
      }
      return (
        <div className={className} data-sensitive="" aria-busy={narrowed}>
          {state.lost && (
            <div role="status" data-passage-gone="block" className="mb-4">
              <GoneNotice icon={SearchX} at={at}>
                {t("The text this link leads to is no longer in the document.")}
              </GoneNotice>
            </div>
          )}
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

/**
 * Reads on until a document reaches as far as it did on screen, so that reading
 * it again takes no text away from a reader who has gone on in it. A page that
 * cannot be read ends it there, with "Show more" for the rest.
 */
async function readAsFar(
  passage: Passage,
  far: Record<PassageSide, number>,
  page: (cursor: string) => Promise<Passage>,
): Promise<Passage> {
  for (const side of ["before", "after"] as const) {
    for (let has = reach(passage)[side]; passage[side] && has < far[side];) {
      const next = await page(passage[side]).catch(() => undefined);
      if (!next) break;
      passage = growPassage(passage, next, side);
      const now = reach(passage)[side];
      if (now === has) break;
      has = now;
    }
  }
  return passage;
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

/** Whether a document that is still there no longer holds the text asked for. */
const isGoneText = (error: unknown) =>
  error instanceof PassageRefused &&
  error.refusal.code === "not_found" &&
  error.refusal.field === "block";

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
  return (
    <div
      className={className}
      role="status"
      data-passage-gone={refusal.field ?? refusal.code}
      // The words asked for are content, which a host's session recording masks.
      data-sensitive=""
    >
      <GoneNotice
        icon={noDocument ? FileX2 : SearchX}
        at={at}
        action={
          !noDocument &&
          onOpenDocument && (
            <Button
              variant="outline"
              size="xs"
              onClick={() => onOpenDocument({ doc: at.doc } as PassageAddress)}
            >
              <SquareArrowOutUpRight aria-hidden />
              {t("Open the document")}
            </Button>
          )
        }
      >
        {goneSentence(at, refusal)}
      </GoneNotice>
    </div>
  );
}

/** One sentence about a place that is gone, and the words that led to it. */
function GoneNotice({
  icon: Icon,
  at,
  action,
  children,
}: {
  icon: React.ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  at: PassageAddress;
  action?: React.ReactNode;
  children: React.ReactNode;
}): React.ReactElement {
  return (
    <div className="flex items-start gap-2 rounded-md border border-dashed border-border p-3 text-sm">
      <Icon aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
      <div className="flex min-w-0 flex-col items-start gap-1.5">
        <p>{children}</p>
        {at.words && (
          <p className="text-muted-foreground" translate="no">
            “{at.words}”
          </p>
        )}
        {action}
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
      return t("{doc} no longer contains this text.", { doc });
    case "edition":
      return t("{doc} is not written in this language.", { doc });
    default:
      return refusal.message;
  }
}
