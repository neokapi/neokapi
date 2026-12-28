import type {
  ChangeRef,
  Passage,
  PassageAddress,
  PassageDocument,
  PassageMark,
  PassageStep,
  PassageText as PassageEdition,
  PassageUnit,
} from "@neokapi/contract-types";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import {
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Circle,
  CircleDashed,
  CircleX,
  Clock,
  Component,
  Ellipsis,
  EyeOff,
  FileText,
  History,
  Info,
  Lock,
  Repeat,
  SearchX,
  SquareArrowOutUpRight,
  TriangleAlert,
} from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { LoadingSpinner } from "../LoadingSpinner";
import { PictureDocContext } from "../preview/DocumentPicture";
import FormatPreview, { lineLook } from "../preview/FormatPreview";
import { runsCodes, runsText, type RenderLine } from "../preview/renderDoc";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { ToggleGroup, ToggleGroupItem } from "../ui/toggle-group";
import { When } from "../ui/when";
import { CopyLink } from "./CopyLink";
import { UnitFixes, type PassageFixes } from "./Fixes";
import { useFoundWords } from "./found";
import type { PassageSide } from "./grow";
import { KeepPlace, PLACE_SELECTOR, revealPlace, scrollBox } from "./KeepPlace";
import { MarkHostContext, MarkIcon, MarkTrigger, useMaker, type MarkHost } from "./MarkPopover";
import { PassageText } from "./PassageText";
import type { ChosenWords } from "./selection";
import {
  editionLocale,
  mainText,
  nearPlace,
  otherText,
  passageDoc,
  placePassage,
  runForms,
  signs,
  type Gap,
  type PlacedText,
  type PlacedUnit,
  type TextSide,
} from "./place";
import { isApproval, isHistory, isRejection, laidOut } from "./marks";
import { headsApart } from "./tables";
import {
  editionName,
  markReasons,
  MARK_KINDS,
  missingViews,
  notRead,
  rungName,
  statusName,
} from "./words";
import styles from "./PassageView.module.css";

/** Which text a passage is read in: the edition asked for, the original, or both. */
export type PassageReading = "edition" | "source" | "both";

/** The rungs a host draws. The view draws the others from the units itself. */
export type DrawnRung = "live" | "rendered";

const NOTHING_UNFOLDED: ReadonlySet<string> = new Set();

/** How far from the edge of the screen the next page of a document is asked for. */
const NEAR = "600px 0px";

/** The text at the place, as a host needs it to act on it. */
export interface PlaceText {
  document: PassageDocument;
  unit: PassageUnit;
  /** The address of the edition being read, to copy into an operation. */
  ref: ChangeRef;
  /** That edition. Its revision is "absent" while nobody has written it. */
  text: PassageEdition;
  /** The language it is written in. */
  locale?: string;
  /** What is recorded about the text, in any of its editions. */
  marks: readonly PassageMark[];
}

/** What a host adds to the place. */
export interface PlaceParts {
  /** Stands where the text is, while the reader writes it. */
  editor?: React.ReactNode;
  /** Beneath the text, before the link. */
  actions?: React.ReactNode;
  /** Beneath the original, wherever that is drawn. It takes the words the reader selects there. */
  withOriginal?: React.ReactNode;
  /** Enter, pressed on the place. */
  onEnter?: () => void;
  /**
   * Goes on to the first text after the place that it fits: the page makes that
   * text the place, and presses Enter there. It reads on in the document until
   * there is one. Each function is followed once.
   */
  goOn?: FitsText;
}

/** Whether a text is one to go on to. */
export type FitsText = (at: PlaceText) => boolean;

/**
 * Whether the page can go on from the place to a text that `fits`: there is one
 * after it, or the document goes on past what the page holds. Never where the
 * page has another place only when it is opened there.
 */
export type CanGoOn = (fits: FitsText) => boolean;

export interface PassageViewProps {
  /** The place in its document, as a checkout or a server answers it. */
  passage: Passage;
  /**
   * Which text to read. Left out, the view keeps its own choice and starts with
   * the edition asked for. With no `onReadingChange` the choice is the host's.
   */
  reading?: PassageReading;
  onReadingChange?: (reading: PassageReading) => void;
  /**
   * Draws the running component or the rendered document, for a host that can.
   * The view uses the richest one the passage reaches, with the words of the
   * place and their marks beneath it. With none, it lays out the units.
   */
  drawers?: Partial<Record<DrawnRung, (step: PassageStep, passage: Passage) => React.ReactNode>>;
  /**
   * Asks for more of the document at one end. The cursor is the one to request
   * the next page with; `growPassage` adds the answer. The view fetches
   * nothing. Absent, it says that the document goes on and offers no button.
   */
  onShowMore?: (side: PassageSide, cursor: string) => void;
  /** The ends a page is being read for. */
  loadingMore?: Partial<Record<PassageSide, boolean>>;
  /**
   * Opens the whole document at the place. The view passes the address, so the
   * document can open on it. With only `passage.link`, the action follows that.
   */
  onOpenDocument?: (ref: PassageAddress) => void;
  /**
   * Makes another unit the place, on the page of a document. A click on a text
   * chooses it, and so do the up and down arrows from the place. The host answers
   * with a passage whose `ref` names the new place. The page also reads on by
   * itself, with `onShowMore`.
   */
  onPlace?: (ref: PassageAddress) => void;
  /**
   * The link that opens a place. With it the place has "Copy link", which names
   * the words the reader has selected there.
   */
  linkOf?: (ref: PassageAddress) => string | undefined;
  /**
   * Puts right what a mark reports, for a host that can. Beneath each text stand
   * the fixes its marks carry, for the reader who may send them.
   */
  fixes?: PassageFixes;
  /** What the reader can do with the text at the place, for a host that takes changes. */
  renderPlace?: (at: PlaceText, canGoOn: CanGoOn) => PlaceParts | undefined;
  /** Opens the thing a mark stands for, from its details. */
  onOpenMark?: (mark: PassageMark) => void;
  /** The display name of whoever made a mark, for a host that knows people. */
  nameOf?: (by: string) => string | undefined;
  /**
   * The revision the text had when the place was recorded. The view says at the
   * place when the text has another one now.
   */
  rev?: string;
  /**
   * Says how far the text at the place has come: written, reviewed, approved. On
   * unless a screen turns it off because it asks about something else there.
   */
  showStatus?: boolean;
  /**
   * Whether the view names the document above the text. Off for a page whose
   * own title does.
   */
  titled?: boolean;
  /**
   * Scroll the page to the place when the view opens. On for a whole document,
   * and off for a container, which opens beside the thing that led to it.
   */
  reveal?: boolean;
  className?: string;
}

/**
 * A place in its document: the text around it, laid out as the document has it,
 * with what is recorded about each part marked on the words it is about.
 *
 * With no interaction a person reads the sentence in its paragraph, in its
 * section, under the document's name. The place asked for carries a bar and the
 * full ink, and the text around it is quieter. A mark opens on a click, a tap
 * and the keyboard's focus.
 */
export function PassageView({
  passage,
  reading: readingProp,
  onReadingChange,
  drawers,
  onShowMore,
  loadingMore,
  onOpenDocument,
  onPlace,
  linkOf,
  fixes,
  renderPlace,
  onOpenMark,
  nameOf,
  rev,
  showStatus = true,
  titled = true,
  reveal,
  className,
}: PassageViewProps): React.ReactElement {
  const { locale: uiLocale } = useNeokapi();
  const asked = passage.ref.edition || undefined;
  const [ownReading, setOwnReading] = React.useState<PassageReading>("edition");
  const reading: PassageReading = asked ? (readingProp ?? ownReading) : "source";
  const first: TextSide = reading === "source" ? "source" : "edition";

  const drawn = passage.ladder.find(
    (s) => s.reached && (s.rung === "live" || s.rung === "rendered") && drawers?.[s.rung],
  );
  const [asText, setAsText] = React.useState(false);
  const picture = drawn && !asText ? drawn : undefined;

  const whole = passage.container.kind === "document";
  const units = React.useMemo(() => placePassage(passage), [passage]);
  const place = `${passage.ref.doc}#${passage.ref.block ?? ""}@${asked ?? ""}`;
  const [unfolded, setUnfolded] = React.useState({ place, gaps: new Set<string>() });
  const open = unfolded.place === place ? unfolded.gaps : NOTHING_UNFOLDED;
  const { units: shown, gaps } = React.useMemo(() => {
    // Beside a picture of the whole, only the place itself is worth its text.
    const focus = units.filter((u) => u.focus);
    if (picture && focus.length > 0) return { units: focus, gaps: [] };
    // A document is read from end to end, and the page scrolls to the place.
    if (whole) return { units, gaps: [] };
    return nearPlace(units, open);
  }, [units, picture, whole, open]);
  const unfold = (gap: Gap) => setUnfolded({ place, gaps: new Set([...open, gap.id]) });
  const apart = picture ? undefined : headsApart(passage.units);
  const byId = React.useMemo(() => new Map(shown.map((u) => [u.id, u])), [shown]);
  const said = React.useMemo(() => signs(shown, passage), [shown, passage]);
  const doc = React.useMemo(() => passageDoc(passage, shown, first), [passage, shown, first]);
  const someWritten = units.some((u) => u.edition);

  const keeper = React.useRef<KeepPlace>(null);
  const revealPage = reveal ?? whole;
  const text = `${passage.ref.doc}@${asked ?? ""}`;
  const drawnAs = picture ? "picture" : "text";
  const shape = `${place}|${drawnAs}`;
  // A document opens with its place in the middle of the page. A reader who
  // then goes on to another place in it is moved no further than it takes, and
  // one who is led there from outside the text sees what is around it.
  const revealed = React.useRef("");
  const chosen = React.useRef<string | undefined>(undefined);
  // The text the keys went on to, until the focus is on it.
  const followed = React.useRef<string | undefined>(undefined);
  // The text a host asked to go on to, until the page is there.
  const entered = React.useRef<string | undefined>(undefined);
  React.useEffect(() => {
    const root = keeper.current?.root.current ?? null;
    const to = chosen.current === passage.ref.block ? "nearest" : "seen";
    revealPlace(root, revealPage && (revealed.current === text ? to : "center"));
    revealed.current = text;
    // A key pressed on a page just drawn runs this for the place it leaves first.
    if (followed.current !== undefined && followed.current === passage.ref.block) {
      root?.querySelector<HTMLElement>(PLACE_SELECTOR)?.focus({ preventScroll: true });
      followed.current = undefined;
    }
    // The place decides when to scroll. Growing and re-reading do not.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [shape]);

  // The text whose fix the reader sent stays where it is on the screen while
  // its words change, until the reader goes on to another place.
  const [fixing, setFixing] = React.useState({ place, unit: "" });
  const held = fixing.place === place && fixing.unit ? fixing.unit : undefined;
  const fixesFor = (u: PlacedUnit, placed: PlacedText) =>
    fixes && (
      <UnitFixes
        key={`${text}#${placed.side}`}
        placed={placed}
        rev={(placed.side === "source" ? u.unit.source : u.unit.edition)?.rev ?? ""}
        proposed={placed.whole.some((m) => m.kind === "proposal")}
        fixes={fixes}
        onSend={() => setFixing({ place, unit: u.id })}
      />
    );

  useFoundWords(() => keeper.current?.root.current, passage.only?.text);

  const { words: _words, occurrence: _occurrence, ...here } = passage.ref;
  const goTo = whole ? onPlace : undefined;
  const choose = (u: PlacedUnit) => {
    // What is recorded about a text that several cells show, and what a reader
    // can do with it, is at one of them.
    const { block } = u.unit.repeats ?? u.unit.ref;
    chosen.current = block === u.unit.ref.block ? block : undefined;
    goTo?.({ ...here, block });
  };
  const focused = shown.find((u) => u.focus);
  const after = (fits: FitsText) =>
    focused && shown.slice(shown.indexOf(focused) + 1).find((u) => fits(placeText(passage, u)));
  const rest = onShowMore && passage.after;
  const canGoOn: CanGoOn = (fits) => !!goTo && !!focused && (!!after(fits) || !!rest);
  const parts = focused && renderPlace?.(placeText(passage, focused), canGoOn);
  const goOn = goTo && parts?.goOn;
  // How far the last request to go on has come: done, or waiting for what comes
  // after the passage it read on from.
  const going = React.useRef<{ on?: FitsText; from?: Passage; done?: boolean }>({});
  const readingOn = !!loadingMore?.after;
  // A host that holds words back until they are saved lets go of them in an
  // effect of its own, and React cleans up every effect before it runs this one.
  React.useEffect(() => {
    if (!goOn) return;
    if (going.current.on !== goOn) going.current = { on: goOn };
    const now = going.current;
    if (now.done) return;
    const to = after(goOn);
    if (to) {
      now.done = true;
      entered.current = to.unit.ref.block;
      choose(to);
    } else if (!rest) {
      now.done = true;
    } else if (!readingOn && now.from !== passage) {
      now.from = passage;
      onShowMore("after", rest);
    }
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [goOn, passage, readingOn]);
  React.useLayoutEffect(() => {
    if (entered.current === undefined) return;
    if (entered.current === passage.ref.block) parts?.onEnter?.();
    entered.current = undefined;
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [place]);
  const writing = !!parts?.editor;
  const wrote = React.useRef(false);
  React.useEffect(() => {
    // The field the reader wrote in is gone, and the keyboard goes on from the text.
    if (wrote.current && !writing && document.activeElement === document.body) {
      keeper.current?.root.current
        ?.querySelector<HTMLElement>(PLACE_SELECTOR)
        ?.focus({ preventScroll: true });
    }
    wrote.current = writing;
  }, [writing]);

  /** What makes a unit a text the reader can choose, and the place one to go on from. */
  const choosing = (u: PlacedUnit): React.HTMLAttributes<HTMLElement> => {
    if (!goTo) return {};
    // The keys go on from the place. Where there is none, they start at the top.
    const start = u === shown[0] && !shown.some((s) => s.focus);
    if (!u.focus) {
      return {
        ...(start && {
          tabIndex: 0,
          onKeyDown: (e) => {
            if (e.target !== e.currentTarget || !["ArrowDown", "Enter"].includes(e.key)) return;
            e.preventDefault();
            followed.current = (u.unit.repeats ?? u.unit.ref).block;
            choose(u);
          },
        }),
        onClick: (e) => {
          // The details of a mark are drawn elsewhere on the page.
          if (e.currentTarget.contains(e.target as Element)) choose(u);
        },
      };
    }
    return {
      tabIndex: 0,
      onKeyDown: (e) => {
        if (e.key === "Enter" && e.target === e.currentTarget && !e.repeat && parts?.onEnter) {
          e.preventDefault();
          parts.onEnter();
          return;
        }
        const by = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
        if (!by || e.target !== e.currentTarget || e.altKey || e.ctrlKey || e.metaKey) return;
        e.preventDefault();
        // A cell that repeats a text would lead back to it.
        let to = shown.findIndex((s) => s.id === u.id) + by;
        while (shown[to]?.unit.repeats) to += by;
        const next = shown[to];
        if (!next) return;
        followed.current = next.unit.ref.block;
        choose(next);
      },
    };
  };
  const linkTo = (side: TextSide, words: ChosenWords | undefined) => {
    // Words of the original are in the document's own edition.
    if (words) {
      return linkOf?.({ ...here, ...(side === "source" ? { edition: undefined } : {}), ...words });
    }
    // The words a link opened the place with are still what it is about.
    return linkOf?.(passage.words?.found ? passage.ref : here);
  };

  const markHost = React.useMemo<MarkHost>(
    () => ({
      ...(onOpenMark ? { onOpenMark } : {}),
      ...(nameOf ? { nameOf } : {}),
      localeOf: (m) => editionLocale(m.ref.edition) ?? passage.document.language,
    }),
    [onOpenMark, nameOf, passage.document.language],
  );

  const renderContent = (line: RenderLine) => {
    const u = byId.get(line.id);
    if (!u) return line.text;
    const main = mainText(u, first);
    return (
      <>
        <PassageText placed={main} focus={u.focus} pictures={u.unit.pictures} />
        {!u.focus && (
          <Aside
            unit={u}
            main={main}
            other={otherText(u, first)}
            {...(someWritten ? { asked } : {})}
            source={passage}
            hidden={said.hidden.has(u.id)}
          />
        )}
      </>
    );
  };

  const renderBlock = (line: RenderLine, block: React.ReactElement) => {
    const u = byId.get(line.id);
    if (!u) return block;
    const main = mainText(u, first);
    const other = u.focus || reading === "both" ? otherText(u, first) : undefined;
    // A text without a translation is its original, which the first words
    // written for it stand in the place of.
    const beside = other ?? (u.focus && writing && here.edition ? u.source : undefined);
    // The lines left out after the place have the button beneath the text.
    const gap = gaps.find((g) => g.side === "before" && g.after === u.id);
    const drawnBlock = (
      <div
        className={cn(styles.unit, u.focus ? styles.place : styles.around)}
        data-both={reading === "both" && beside ? "true" : undefined}
        data-writing={(u.focus && writing) || undefined}
        data-role={u.unit.role}
        data-passage-unit={u.id}
        {...(u.focus ? { "data-passage-place": "true", "aria-current": "location" } : {})}
        {...choosing(u)}
      >
        <div>
          {u.focus && parts?.editor ? (
            parts.editor
          ) : (
            <>
              {block}
              {u.focus && <Forms placed={main} />}
              {fixesFor(u, main)}
            </>
          )}
        </div>
        {beside && (
          <div className={styles.other}>
            {u.focus && (
              <span className={styles.otherName}>{editionName(beside.edition, uiLocale)}</span>
            )}
            <div {...lineLook(line)}>
              <PassageText placed={beside} focus={u.focus} />
            </div>
            {u.focus && <Forms placed={beside} />}
            {fixesFor(u, beside)}
            {u.focus && beside.side === "source" && parts?.withOriginal && (
              <div className={styles.actions}>{parts.withOriginal}</div>
            )}
          </div>
        )}
        {u.focus && (
          <PlaceDetails
            unit={u}
            main={main}
            other={other}
            passage={passage}
            recorded={rev}
            showStatus={showStatus}
            {...(goTo && u.unit.repeats ? { onRepeated: () => choose(u) } : {})}
          />
        )}
        {u.focus && !parts?.editor && (parts?.actions || linkOf) && (
          <div className={styles.actions}>
            {parts?.actions}
            {main.side === "source" && parts?.withOriginal}
            {linkOf && (
              <CopyLink
                key={place}
                side={main.side}
                // The forms of a plural are texts of their own beneath this one.
                {...(runForms(main.runs).length === 0 ? { text: main.text } : {})}
                linkTo={(words) => linkTo(main.side, words)}
              />
            )}
          </div>
        )}
        {gap && !gapInTable(gap) && <Unfold gap={gap} onUnfold={unfold} />}
      </div>
    );
    if (picture || said.others !== u.id) return drawnBlock;
    return (
      <>
        <h2 className={styles.others}>{t("Other blocks in this file")}</h2>
        {drawnBlock}
      </>
    );
  };

  // Lines left out of a table are missed between two of its rows.
  const gapInTable = (gap: Gap) => {
    const above = gap.after ? byId.get(gap.after)?.unit.cell?.table : undefined;
    const below = shown[shown.findIndex((u) => u.id === gap.after) + 1]?.unit.cell?.table;
    return above !== undefined && above === below;
  };

  const more = (side: PassageSide) => {
    // What the view holds and left out comes before what it has to ask for.
    const held = gaps.find((g) => g.side === side && (side === "after" || !g.after));
    return (
      <ShowMore
        side={side}
        {...(held ? { onUnfold: () => unfold(held) } : {})}
        cursor={side === "before" ? passage.before : passage.after}
        goesOn={side === "before" ? passage.container.more_before : passage.container.more_after}
        loading={loadingMore?.[side] ?? false}
        onSight={goTo !== undefined}
        {...(onShowMore ? { onShowMore } : {})}
      />
    );
  };

  const renderRowGap = (above: readonly RenderLine[]) => {
    const gap = gaps.find((g) => above.some((l) => l.id === g.after));
    if (gap) return <Unfold gap={gap} onUnfold={unfold} />;
    return apart && byId.get(above[0]?.id)?.unit.cell?.table === apart ? more("before") : undefined;
  };

  return (
    <MarkHostContext.Provider value={markHost}>
      <section
        className={cn(styles.view, "flex min-w-0 flex-col gap-3", className)}
        aria-label={passage.document.title}
        // Content, which a host's session recording masks.
        data-sensitive=""
        data-passage-rung={picture?.rung ?? textRung(passage)}
        data-page={goTo ? true : undefined}
      >
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 empty:hidden">
          {titled && <Title passage={passage} units={units} />}
          {drawn && (
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              className={styles.choice}
              aria-label={t("How to show it")}
              value={asText ? "text" : "picture"}
              onValueChange={(v) => v && setAsText(v === "text")}
            >
              <ToggleGroupItem value="picture">{rungName(drawn.rung)}</ToggleGroupItem>
              <ToggleGroupItem value="text">{t("Text", "how a text is shown")}</ToggleGroupItem>
            </ToggleGroup>
          )}
          {asked && someWritten && (onReadingChange || !readingProp) && (
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              className={styles.choice}
              aria-label={t("Language to read")}
              value={reading}
              onValueChange={(v) => {
                if (!v) return;
                setOwnReading(v as PassageReading);
                onReadingChange?.(v as PassageReading);
              }}
            >
              <ToggleGroupItem value="edition">{editionName(asked, uiLocale)}</ToggleGroupItem>
              <ToggleGroupItem value="source">
                {editionName(passage.document.language, uiLocale)}
              </ToggleGroupItem>
              <ToggleGroupItem value="both">{t("Both", "both languages")}</ToggleGroupItem>
            </ToggleGroup>
          )}
          {!goTo && (
            <OpenDocument passage={passage} {...(onOpenDocument ? { onOpenDocument } : {})} />
          )}
        </div>

        <KeepPlace
          ref={keeper}
          within={`${text}|${drawnAs}`}
          place={held ?? units.find((u) => u.focus)?.id}
          className="flex min-w-0 flex-col gap-1.5"
        >
          {picture && (
            <div className={styles.picture}>
              {drawers?.[picture.rung as DrawnRung]?.(picture, passage)}
            </div>
          )}
          {!picture && !apart && more("before")}
          <PictureDocContext.Provider value={passage.document.doc}>
            <FormatPreview
              doc={doc}
              surface="app"
              renderContent={renderContent}
              renderBlock={renderBlock}
              renderRowGap={renderRowGap}
            />
          </PictureDocContext.Provider>
          {!picture && more("after")}
        </KeepPlace>

        <div className="flex flex-wrap items-center gap-x-1 gap-y-1 empty:hidden">
          {/* A reader who chose the text has the better view one press away. */}
          {!drawn && <ShownAs passage={passage} rung={textRung(passage)} />}
          <NotRead passage={passage} />
        </div>
      </section>
    </MarkHostContext.Provider>
  );
}

/** The text at the place, in the edition asked for. */
export function placeText(passage: Passage, { unit }: Pick<PlacedUnit, "unit">): PlaceText {
  const { document, ref } = passage;
  const { edition } = unit;
  const locale = edition ? editionLocale(ref.edition) : document.language;
  return {
    document,
    unit,
    ref: { ...unit.ref, ...(edition && ref.edition && { edition: ref.edition }) },
    text: edition ?? unit.source,
    ...(locale && { locale }),
    marks: passage.marks.filter(
      (m) => m.ref.doc === unit.ref.doc && m.ref.block === unit.ref.block,
    ),
  };
}

/** The way the units themselves are drawn: laid out, where something records how. */
function textRung(passage: Passage): "laid_out" | "neighbours" {
  return laidOut(passage) ? "laid_out" : "neighbours";
}

// ── Above the text ───────────────────────────────────────────────────────────

/** The document, and the part of it, where the text does not name that itself. */
function Title({
  passage,
  units,
}: {
  passage: Passage;
  units: readonly PlacedUnit[];
}): React.ReactElement {
  const { container, document } = passage;
  const said = units.some(
    (u) =>
      u.unit.role === "heading" &&
      (u.source.text.trim() === container.title || u.edition?.text.trim() === container.title),
  );
  const part =
    container.title && container.title !== document.title && !said ? container.title : undefined;
  const Part = container.kind === "component" ? Component : null;
  return (
    <div className="flex min-w-0 flex-1 basis-40 items-center gap-1.5 text-sm">
      <FileText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <span className="truncate font-medium text-foreground" title={document.doc} translate="no">
        {document.title}
      </span>
      {part && (
        <>
          <ChevronRight aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
          {Part && <Part aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />}
          <span className="truncate text-muted-foreground" translate="no">
            {part}
          </span>
        </>
      )}
    </div>
  );
}

function OpenDocument({
  passage,
  onOpenDocument,
}: {
  passage: Passage;
  onOpenDocument?: (ref: PassageAddress) => void;
}): React.ReactElement | null {
  // A link to a document that is all here already leads nowhere new. A host
  // that opens the document itself has more to show there.
  const allHere = passage.container.kind === "document" && !passage.before && !passage.after;
  if (allHere && !onOpenDocument) return null;
  const open = t("Open the document");
  if (passage.link) {
    return (
      <Button variant="ghost" size="sm" asChild>
        <a
          href={passage.link}
          onClick={(e) => {
            // A new tab or a new window is the browser's to open.
            if (!onOpenDocument || e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
            e.preventDefault();
            onOpenDocument(passage.ref);
          }}
        >
          <SquareArrowOutUpRight aria-hidden />
          <span className={styles.openName}>{open}</span>
        </a>
      </Button>
    );
  }
  if (!onOpenDocument) return null;
  return (
    <Button variant="ghost" size="sm" onClick={() => onOpenDocument(passage.ref)}>
      <SquareArrowOutUpRight aria-hidden />
      <span className={styles.openName}>{open}</span>
    </Button>
  );
}

function ShowMore({
  side,
  cursor,
  goesOn,
  loading,
  onSight,
  onUnfold,
  onShowMore,
}: {
  side: PassageSide;
  cursor: string | undefined;
  goesOn: boolean;
  loading: boolean;
  /** Asks without a press when the reader comes near, on the page of a document. */
  onSight: boolean;
  onUnfold?: () => void;
  onShowMore?: (side: PassageSide, cursor: string) => void;
}): React.ReactElement | null {
  const ask = cursor && onShowMore ? () => onShowMore(side, cursor) : undefined;
  const onClick = onUnfold ?? ask;
  const button = React.useRef<HTMLButtonElement>(null);
  const latest = React.useRef(ask);
  latest.current = ask;
  // Each page is asked for once by itself. After one that failed, the press is
  // the reader's.
  const askedFor = React.useRef<string | undefined>(undefined);
  React.useEffect(() => {
    if (!onSight || !cursor || !button.current || typeof IntersectionObserver === "undefined") {
      return;
    }
    // The margin counts from the box that scrolls, which on a page with a bar at
    // the top is not the window.
    const box = scrollBox(button.current);
    const seen = new IntersectionObserver(
      (entries) => {
        if (askedFor.current === cursor || !entries.some((e) => e.isIntersecting)) return;
        askedFor.current = cursor;
        latest.current?.();
      },
      { root: box === document.scrollingElement ? null : box, rootMargin: NEAR },
    );
    seen.observe(button.current);
    return () => seen.disconnect();
  }, [onSight, cursor]);
  if (!onClick) {
    if (!goesOn && !cursor) return null;
    return (
      <p className="text-center text-[11px] text-muted-foreground">
        {side === "before" ? t("There is more before this") : t("There is more after this")}
      </p>
    );
  }
  const Icon = side === "before" ? ChevronUp : ChevronDown;
  return (
    <Button
      ref={button}
      variant="ghost"
      size="sm"
      className="w-full text-muted-foreground"
      disabled={loading}
      onClick={onClick}
    >
      {loading ? <LoadingSpinner size="sm" /> : <Icon aria-hidden />}
      {side === "before" ? t("Show more before") : t("Show more after")}
    </Button>
  );
}

/** Shows the lines a gap stands for, where they are missing. */
function Unfold({ gap, onUnfold }: { gap: Gap; onUnfold: (gap: Gap) => void }): React.ReactElement {
  return (
    <Button
      variant="ghost"
      size="xs"
      className={styles.gap}
      onClick={() => onUnfold(gap)}
      data-passage-gap={gap.count}
    >
      <Ellipsis aria-hidden />
      {t("Show {count} more", { count: gap.count })}
    </Button>
  );
}

// ── Beside the text ──────────────────────────────────────────────────────────

/** What stands after a quieter unit: what is recorded about all of it. */
function Aside({
  unit,
  main,
  other,
  asked,
  source,
  hidden,
}: {
  unit: PlacedUnit;
  main: PlacedText;
  other: PlacedText | undefined;
  asked?: string;
  source: Passage;
  /** Whether to say here that the document hides the text. */
  hidden: boolean;
}): React.ReactElement | null {
  const untold = unit.missing && asked !== undefined && main.side === "source";
  // A note about the original is worth knowing to a reader of its translation.
  const marks = [...main.whole, ...(other?.whole ?? [])].filter((m) => !isHistory(m));
  if (marks.length === 0 && !untold && !hidden) return null;
  return (
    <span className={styles.aside}>
      {hidden && (
        <span className={styles.asideText}>
          <EyeOff aria-hidden className={styles.asideIcon} />
          {t("Hidden", "the document holds this text and does not show it")}
        </span>
      )}
      {untold && (
        <span className={styles.asideText}>{notWritten(asked, source.document.language)}</span>
      )}
      {marks.length > 0 && (
        <MarkTrigger
          marks={marks}
          className={styles.asideMarks}
          data-passage-mark={marks.map((m) => m.kind).join(" ")}
        >
          {marks.slice(0, 3).map((m, i) => (
            <MarkIcon key={i} mark={m} className={styles.markIcon} />
          ))}
          {/* An icon alone has no text to press or to hear. */}
          <span className="sr-only">{t("Recorded about this block")}</span>
        </MarkTrigger>
      )}
    </span>
  );
}

function notWritten(asked: string, language: string | undefined): string {
  return editionLocale(asked) === language ? t("Not written yet") : t("Not translated yet");
}

/** Every form of the plurals and selects in a text, beneath the text itself. */
function Forms({ placed }: { placed: PlacedText }): React.ReactElement {
  return (
    <>
      {runForms(placed.runs).map((f, i) => (
        <dl key={i} className={styles.forms}>
          {f.forms.map(({ form, runs }) => (
            <React.Fragment key={form}>
              <dt translate="no">{form}</dt>
              <dd>
                <PassageText
                  placed={{
                    ...placed,
                    runs,
                    text: runsText(runs),
                    codes: runsCodes(runs),
                    marks: [],
                    whole: [],
                    words: undefined,
                  }}
                />
              </dd>
            </React.Fragment>
          ))}
        </dl>
      ))}
    </>
  );
}

/** What a reader of the place needs beside its words. */
function PlaceDetails({
  unit,
  main,
  other,
  passage,
  recorded,
  showStatus,
  onRepeated,
}: {
  unit: PlacedUnit;
  main: PlacedText;
  other: PlacedText | undefined;
  passage: Passage;
  recorded: string | undefined;
  showStatus: boolean;
  /** Goes to the text this one repeats. */
  onRepeated?: () => void;
}): React.ReactElement | null {
  const madeBy = useMaker();
  const { words, ref, document } = passage;
  const text = unit.edition ?? unit.source;
  const gone = words !== undefined && !words.found;
  const now = (ref.edition ? unit.unit.edition : unit.unit.source)?.rev;
  const whole = [...main.whole, ...(other?.whole ?? [])];
  const facts: React.ReactElement[] = [];
  // Words that are gone say it for themselves.
  if (recorded && now && recorded !== now && !gone) {
    facts.push(
      <Fact key="changed" icon={History}>
        {t("This block has changed since", "since the place was recorded")}
      </Fact>,
    );
  }
  if (unit.missing && ref.edition) {
    facts.push(
      <Fact key="missing" icon={CircleDashed}>
        {notWritten(ref.edition, document.language)}
      </Fact>,
    );
  }
  if (unit.unit.repeats) {
    facts.push(
      <Fact key="repeats" icon={Repeat}>
        {t("The same text as in another cell")}
        {onRepeated && (
          <Button variant="link" size="xs" className="h-auto p-0" onClick={onRepeated}>
            {t("Go to that cell")}
          </Button>
        )}
      </Fact>,
    );
  } else if (unit.unit.fixed) {
    facts.push(
      <Fact key="fixed" icon={Lock}>
        {t("The same in every language")}
      </Fact>,
    );
  }
  const others = unit.unit.cell?.others ?? 0;
  if (others > 0) {
    facts.push(
      <Fact key="others" icon={Repeat}>
        {t("{count, plural, one {Also in # other cell} other {Also in # other cells}}", {
          count: others,
        })}
      </Fact>,
    );
  }
  if (unit.unit.hidden) {
    facts.push(
      <Fact key="hidden" icon={EyeOff}>
        {t("Hidden in the document")}
      </Fact>,
    );
  }
  if (text.stale) {
    facts.push(
      <Fact key="stale" icon={TriangleAlert} tone="warning">
        {t("The original has changed since")}
      </Fact>,
    );
  }
  if (text.waiting) {
    facts.push(
      <Fact key="waiting" icon={Clock}>
        {t("Waiting for approval")}
      </Fact>,
    );
  }
  // A decision is one line wherever it comes from. Where the decision itself is
  // recorded, that is the line, with who made it and when.
  if (text.rejected && !whole.some(isRejection)) {
    facts.push(
      <Fact key="rejected" icon={CircleX}>
        {t("Rejected")}
      </Fact>,
    );
  }
  const status = text.waiting || text.rejected || !showStatus ? undefined : text.status;
  const approved = status === "established" && !whole.some(isApproval);
  if (status && status !== "established") {
    facts.push(
      <Fact key="status" icon={Circle}>
        {statusName(text.side, status)}
      </Fact>,
    );
  }
  if (!gone && facts.length === 0 && whole.length === 0 && !approved) return null;
  const Approval = MARK_KINDS.decision.icon;
  return (
    <div className={styles.details}>
      {gone && (
        <p className={styles.notice}>
          <SearchX aria-hidden className="mt-0.5 size-3.5 shrink-0" />
          <span>
            {words.count
              ? t("“{words}” is here, but fewer times than when this place was linked.", {
                  words: ref.words ?? "",
                })
              : t("The wording has changed. “{words}” is no longer in this block.", {
                  words: ref.words ?? "",
                })}
          </span>
        </p>
      )}
      {facts.length > 0 && <div className={styles.facts}>{facts}</div>}
      {(whole.length > 0 || approved) && (
        <ul className={styles.records}>
          {approved && (
            <li className={styles.record}>
              <Approval aria-hidden className="mt-0.5 size-3.5 shrink-0" />
              {statusName("edition", "established")}
            </li>
          )}
          {whole.map((m, i) => (
            <li key={`${m.kind}:${m.id}:${i}`}>
              <MarkTrigger marks={[m]} className={styles.record} data-passage-mark={m.kind}>
                <MarkIcon mark={m} className="mt-0.5 size-3.5 shrink-0" />
                <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
                  <span translate="no">{m.title}</span>
                  {markReasons(m) && <span>{markReasons(m)}</span>}
                  {(m.by || m.at) && (
                    <span className="text-[11px] text-muted-foreground" translate="no">
                      {madeBy(m)}
                      {m.by && m.at && " · "}
                      {m.at && <When iso={m.at} dateStyle="medium" timeStyle="none" />}
                    </span>
                  )}
                </span>
              </MarkTrigger>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function Fact({
  icon: Icon,
  tone,
  children,
}: {
  icon: React.ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  tone?: "warning";
  children: React.ReactNode;
}): React.ReactElement {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 text-xs",
        tone === "warning" ? "text-warning-ink" : "text-muted-foreground",
      )}
    >
      <Icon aria-hidden className="size-3.5 shrink-0" />
      {children}
    </span>
  );
}

// ── Below the text ───────────────────────────────────────────────────────────

/** That a better view exists, and why it is not here. Nothing when there is none. */
function ShownAs({
  passage,
  rung,
}: {
  passage: Passage;
  rung: PassageStep["rung"];
}): React.ReactElement | null {
  const missing = missingViews(passage, rung);
  if (missing.length === 0) return null;
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="xs" className="font-normal text-muted-foreground">
          <Info aria-hidden />
          {rungName(rung)}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        collisionPadding={12}
        className="w-80 max-w-[calc(100vw-1.5rem)] p-3"
        aria-label={t("Other ways to see this block")}
      >
        <ul className="flex flex-col gap-2.5">
          {missing.map(({ step, why }) => (
            <li key={step.rung} data-rung={step.rung}>
              <p className="text-sm">{rungName(step.rung)}</p>
              {isWebAddress(step.url) ? (
                <a
                  className="text-xs underline underline-offset-2"
                  href={step.url}
                  target="_blank"
                  rel="noreferrer"
                >
                  {t("Open in a new tab")}
                </a>
              ) : (
                <p className="text-xs text-muted-foreground">{why}</p>
              )}
            </li>
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

/** A path on a server is for the host to open: it means nothing on its own. */
const isWebAddress = (url: string | undefined): url is string => !!url && /^https?:\/\//.test(url);

/** What was not checked or could not be read, so that no marks never reads as nothing found. */
function NotRead({ passage }: { passage: Passage }): React.ReactElement {
  return (
    <>
      {notRead(passage).map(({ why, text }) => (
        <span
          key={why}
          className="inline-flex items-start gap-1 px-2 text-xs text-muted-foreground"
          data-passage-unread={why}
        >
          <CircleDashed aria-hidden className="mt-0.5 size-3 shrink-0" />
          {text}
        </span>
      ))}
    </>
  );
}
