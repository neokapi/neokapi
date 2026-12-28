// Review: everything of the project that waits for a person, as one list, and
// beside it the item in its document with what decides it. The list holds the
// suggestions and the texts of the folder on this machine. Where a team decides
// on a Bowrain server, a link leads to the project's Review there.

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink, MoreHorizontal, RefreshCw, Sparkles } from "lucide-react";
import type { ChangePort } from "@neokapi/editor";
import {
  QuestionScreen,
  ReviewView,
  decisionForRow,
  type QueueFilter,
  type QueueKind,
  type QueueScope,
} from "@neokapi/project-screens";
import {
  Button,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  ErrorNotice,
  HelpButton,
  ListDetailEmpty,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  localeLabel,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useActiveFilter } from "../context/ActiveFilterContext";
import { useTypedText } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import { tabChanges } from "../lib/changes";
import { usePassages } from "../lib/passages";
import { qk } from "../lib/queryKeys";
import { useQuestions } from "../lib/questions";
import {
  listsQuestions,
  questionEntry,
  waitingCounts,
  waitingList,
  type ReviewNarrowing,
  type Waiting,
} from "../lib/reviewQueue";
import { useReviewTexts } from "../lib/reviewTexts";
import type { OpenDocument } from "../lib/screenTargets";
import type {
  CheckWarning,
  ProjectFilter,
  ReviewContext,
  ReviewItem,
  ReviewLanguage,
  ReviewUnitDetail,
} from "../types/api";
import { PageCommand } from "./PlaceFrame";
import { venueReviewLink } from "./SharePanel";
import type { RunAIAction } from "./review/AIHelp";
import { ApprovePassing } from "./review/ApprovePassing";
import { PreReviewDialog, type RunPreReview } from "./review/PreReviewDialog";
import { TextPane } from "./review/TextPane";

/** What the list is narrowed to when another page opens it. */
export interface ReviewScope {
  collection?: string;
  locale?: string;
}

export interface ReviewPageProps {
  tabID: string;
  /** The kind the address names. */
  kind?: QueueKind;
  /** The question the address names, by its row on Home (`suggested:<id>`, `conflict:<id>`). */
  row?: string;
  /** Narrows the translations to a collection and a language on entry. */
  scope?: ReviewScope;
  /** The project translates its content. Without it, only suggestions wait. */
  languages?: boolean;
  /** Opens the document a text is in, at the text. Absent, the page has no way there. */
  onOpenDocument?: OpenDocument;
  onNavigate?: (view: string) => void;
  /** The texts that wait, in place of the backend's (stories and tests). */
  items?: ReviewItem[];
  itemLanguages?: ReviewLanguage[];
  warnings?: CheckWarning[];
  /** The change service to read from and write to; the tab's when absent. */
  changes?: ChangePort;
  loadUnit?: (item: ReviewItem) => Promise<ReviewUnitDetail | null>;
  loadSourceContext?: (item: ReviewItem) => Promise<ReviewContext | null>;
  onAIAction?: RunAIAction;
  onPreReview?: RunPreReview;
}

/**
 * Where a person was in a project's list when they went to another page: what
 * it was narrowed to, the item they were at, and its place in the list, for one
 * that has left it meanwhile.
 */
interface Position {
  narrowed: ReviewNarrowing;
  picked?: string;
  index: number;
}

/** The last position in each project's list, by tab, while the app runs. */
const lastPosition = new Map<string, Position>();

/** Opens a project's list at its start the next time. */
export function forgetReviewPosition(tabID: string): void {
  lastPosition.delete(tabID);
}

/** Where the page opens: at what the address asks for, else where the person was. */
function opening({ tabID, kind, row, scope }: ReviewPageProps): Position {
  const last = lastPosition.get(tabID);
  if (row) return { narrowed: {}, index: 0 };
  if (last && (!kind || last.narrowed.kind === kind)) return last;
  // Another page opens the list at its start, narrowed or not.
  return { narrowed: { kind, ...(!last && scope) }, index: 0 };
}

/** How many items the list draws at a time. */
const PAGE = 50;

export function ReviewPage(props: ReviewPageProps) {
  const { tabID, row, languages = true, onOpenDocument, onNavigate, loadUnit } = props;
  const [from] = useState(() => opening(props));
  const [narrowed, setNarrowed] = useState<ReviewNarrowing>(from.narrowed);
  const [picked, setPicked] = useState(from.picked);
  // The question the address names, until the person picks another item.
  const [asked, setAsked] = useState(row);
  // What the person put off, until the page is opened again: later records nothing.
  const [later, setLater] = useState<ReadonlySet<string>>(() => new Set());
  const [drawn, setDrawn] = useState(PAGE);
  const [preReview, setPreReview] = useState(false);
  const { leave } = useTypedText();
  const { active, setActive } = useActiveFilter();

  const passages = usePassages(tabID);
  const questions = useQuestions(tabID, passages.read, listsQuestions(narrowed));
  const { items, itemLanguages, warnings } = props;
  const given = useMemo(
    () => items && { pending: items, languages: itemLanguages, warnings },
    [items, itemLanguages, warnings],
  );
  const texts = useReviewTexts(tabID, active, { enabled: languages, given });
  const changes = useMemo(() => props.changes ?? tabChanges(tabID), [props.changes, tabID]);
  const server = useQuery({
    queryKey: qk.projectServer(tabID),
    queryFn: () => api.getProjectServer(tabID),
  });

  const { decisions } = questions;
  const waiting = useMemo(
    () => waitingList(decisions ?? [], texts.items ?? [], narrowed),
    [decisions, texts.items, narrowed],
  );
  const left = useMemo(() => waiting.filter((w) => !later.has(w.key)), [waiting, later]);
  const counts = useMemo(
    () => waitingCounts(decisions ?? [], texts.items ?? [], texts.languages, narrowed),
    [decisions, texts.items, texts.languages, narrowed],
  );

  // The questions are read in a moment and come first, so the list waits for
  // them. The texts join it when they are there.
  const questionsRead = !!decisions || !!questions.error;
  const textsRead = !!texts.items || !!texts.error;
  const wantsTexts = narrowed.kind !== "suggestion";

  // The item open beside the list: the one the address or the person picked,
  // else the one that took its place.
  const target = asked && decisions ? decisionForRow(decisions, asked) : undefined;
  const wanted = asked ? target && questionEntry(target).key : picked;
  const gone = !!asked && questionsRead && !target;
  const place = useRef(from.index);
  const found = left.findIndex((w) => w.key === wanted);
  const index = found >= 0 ? found : Math.min(place.current, left.length - 1);
  // An item that is not there yet can come with the texts.
  const pending = found < 0 && !!wanted && !textsRead && wantsTexts;
  const open: Waiting | undefined =
    gone || !questionsRead || pending ? undefined : (left[index] ?? undefined);
  const openKey = open?.key;
  useEffect(() => {
    if (openKey === undefined) return;
    place.current = index;
    // It stays open while others join the list above it.
    setPicked(openKey);
    setAsked(undefined);
  }, [openKey, index]);
  useEffect(() => {
    if (!given) lastPosition.set(tabID, { narrowed, picked, index: place.current });
  }, [tabID, given, narrowed, picked, index]);

  // Changes what the list holds, and asks first when that takes away the text
  // the person is writing.
  const narrow = (to: ReviewNarrowing) => {
    const next = { ...narrowed, ...to };
    // Findings are asked of translations alone.
    if (next.kind !== "translation") next.findings = undefined;
    leave(
      () => {
        setNarrowed(next);
        setAsked(undefined);
        setDrawn(PAGE);
        place.current = 0;
      },
      () => !waitingList(decisions ?? [], texts.items ?? [], next).some((w) => w.key === openKey),
    );
  };
  const pick = (key: string) =>
    key !== openKey &&
    leave(() => {
      setAsked(undefined);
      setPicked(key);
    });
  const putOff = (w: Waiting) => setLater((before) => new Set(before).add(w.key));

  const scopes: QueueScope[] = [];
  if (narrowed.collection) {
    scopes.push({
      id: "collection",
      what: t("Collection"),
      label: narrowed.collection,
      onClear: () => narrow({ collection: undefined }),
    });
  }
  const filterLabel = languages && active ? filterLine(active) : undefined;
  if (filterLabel) {
    scopes.push({
      id: "filter",
      what: t("Active filter"),
      label: filterLabel,
      onClear: () => leave(() => void setActive("")),
    });
  }

  const collections = useMemo(
    () => [...new Set((texts.items ?? []).flatMap((it) => it.collection || []))].sort(),
    [texts.items],
  );
  const translations = waiting.filter((w) => w.entry.kind === "translation");
  // What the person left for later is not approved with the rest. A translation
  // of an earlier original is approved on its own, beside the original of now.
  const clean = translations.flatMap((w) =>
    w.text?.has_findings === false && !later.has(w.key) ? w.text : [],
  );
  const passing = clean.filter((it) => !it.stale);
  const scorable = (texts.items ?? []).filter(
    (it) =>
      !it.is_source &&
      (!narrowed.locale || it.locale === narrowed.locale) &&
      (!narrowed.collection || it.collection === narrowed.collection),
  ).length;
  const link = venueReviewLink(server.data);
  const teamReview = link && (
    <Button size="sm" variant="outline" asChild>
      <a href={link} target="_blank" rel="noopener noreferrer" data-slot="review-open-bowrain">
        {t("Review in Bowrain")}
        <ExternalLink aria-hidden />
      </a>
    </Button>
  );

  const shown = Math.max(drawn, index + PAGE / 2);
  const reading = wantsTexts && !textsRead;
  const error =
    left.length > 0
      ? undefined
      : (narrowed.kind !== "source" && narrowed.kind !== "translation" && questions.error) ||
        (wantsTexts && texts.error) ||
        undefined;
  const readAgain = () => {
    questions.readAgain();
    void texts.readAgain();
  };
  const filter: QueueFilter = { kind: narrowed.kind, locale: narrowed.locale };

  return (
    <>
      <ReviewView
        entries={questionsRead ? left.slice(0, shown).map((w) => w.entry) : null}
        counts={questionsRead ? counts : undefined}
        error={error}
        onRetry={readAgain}
        filter={filter}
        onFilter={({ kind, locale }) => narrow({ kind, locale })}
        // One person decides on this machine.
        assigns={false}
        moreFilters={
          narrowed.kind === "translation" && (
            <FindingsFilter
              value={narrowed.findings}
              onChange={(findings) => narrow({ findings })}
            />
          )
        }
        scopes={scopes}
        onShowAll={() => {
          if (filterLabel) void setActive("");
          narrow({
            kind: undefined,
            locale: undefined,
            collection: undefined,
            findings: undefined,
          });
        }}
        selected={openKey ?? null}
        onSelect={pick}
        onMore={reading ? () => {} : left.length > shown ? () => setDrawn(shown + PAGE) : undefined}
        loadingMore={reading}
        looking={questions.looking}
        later={
          left.length < waiting.length
            ? { count: waiting.length - left.length, onShow: () => setLater(new Set()) }
            : undefined
        }
        notice={
          <Unread
            warnings={texts.warnings}
            error={left.length > 0 ? (questions.error ?? texts.error ?? undefined) : undefined}
          />
        }
        emptyTitle={
          texts.warnings.length > 0
            ? t("Nothing waits in the content that could be read.")
            : undefined
        }
        emptyAction={
          teamReview ??
          (onNavigate && (
            <Button size="sm" variant="outline" onClick={() => onNavigate("home:overview")}>
              {t("Go to Home")}
            </Button>
          ))
        }
        actions={
          <>
            {narrowed.kind === "translation" && translations.length > 0 && (
              <ApprovePassing
                tabID={tabID}
                passing={passing}
                staying={translations.length - passing.length}
                outdated={clean.length - passing.length}
                changes={changes}
                loadUnit={loadUnit}
                leave={(go) => leave(go, () => passing.some((it) => it === open?.text))}
                onApproved={texts.takeOut}
                onChanged={texts.change}
              />
            )}
            {teamReview}
            {open?.entry.kind === "suggestion" && <PageCommand command="kapi rules" />}
            <HelpButton topic="decide" />
            <MoreActions
              collections={collections}
              collection={narrowed.collection}
              onCollection={(collection) => narrow({ collection })}
              onPreReview={scorable > 0 ? () => setPreReview(true) : undefined}
              onReadAgain={readAgain}
              reading={texts.reading}
            />
          </>
        }
        detail={
          gone ? (
            <ListDetailEmpty
              title={t("This no longer waits.")}
              action={
                left.length > 0 ? (
                  <Button size="sm" variant="outline" onClick={() => pick(left[0]!.key)}>
                    {t("Open the first that does")}
                  </Button>
                ) : undefined
              }
            />
          ) : (
            open &&
            (open.text ? (
              <TextPane
                key={open.key}
                tabID={tabID}
                item={open.text}
                changes={changes}
                passages={passages}
                loadUnit={loadUnit}
                loadSourceContext={props.loadSourceContext}
                onAIAction={props.onAIAction}
                onOpenDocument={
                  onOpenDocument && ((at) => leave(() => onOpenDocument(at, "review")))
                }
                onDecided={() => texts.takeOut(open.text!)}
                onLater={() => putOff(open)}
                onEdited={(to) =>
                  // An edit moves an original on its own way, and with it what waits.
                  to ? texts.change(open.text!, to) : void texts.readAgain()
                }
              />
            ) : (
              <QuestionScreen
                key="question"
                port={questions.port}
                id={open.entry.id}
                onAnswered={(answer) => answer === "later" && putOff(open)}
                onOpenDocument={onOpenDocument && ((at) => onOpenDocument(at, "review"))}
                gone={null}
              />
            ))
          )
        }
      />
      {preReview && (
        <PreReviewDialog
          tabID={tabID}
          locale={narrowed.locale}
          collection={narrowed.collection}
          count={scorable}
          run={props.onPreReview}
          onClose={() => setPreReview(false)}
          onDone={() => void texts.readAgain()}
        />
      )}
    </>
  );
}

/** What the project's Active Filter narrows the texts to. */
function filterLine(filter: ProjectFilter): string | undefined {
  const parts = [
    filter.languages?.map((l) => localeLabel(l)).join(", "),
    filter.collections?.join(", "),
    filter.glob?.trim(),
  ].filter(Boolean);
  if (parts.length === 0) return undefined;
  return [filter.name, parts.join(" · ")].filter(Boolean).join(": ");
}

/** The translations with findings, the ones without, or both. */
function FindingsFilter({
  value,
  onChange,
}: {
  value: ReviewNarrowing["findings"];
  onChange: (value: ReviewNarrowing["findings"]) => void;
}) {
  return (
    <Select
      value={value ?? "any"}
      onValueChange={(v) => onChange(v === "any" ? undefined : (v as "with" | "without"))}
    >
      <SelectTrigger
        size="sm"
        className="text-[0.8rem]"
        aria-label={t("Findings")}
        data-slot="review-findings-filter"
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="any">{t("With and without findings")}</SelectItem>
        <SelectItem value="with">{t("With findings")}</SelectItem>
        <SelectItem value="without">{t("Without findings")}</SelectItem>
      </SelectContent>
    </Select>
  );
}

/** What of the project the list could not read. */
function Unread({ warnings, error }: { warnings: CheckWarning[]; error?: Error }) {
  if (warnings.length === 0 && !error) return null;
  return (
    <div className="space-y-2">
      {error && (
        <ErrorNotice
          error={error}
          title={t("Some of what waits could not be read")}
          variant="inline"
        />
      )}
      {warnings.length > 0 && (
        <div data-slot="review-unread">
          <p className="font-medium">{t("Some declared content was not read")}</p>
          <ul className="text-xs text-muted-foreground">
            {warnings.map((w) => (
              <li key={`${w.source}#${w.code}`}>{w.message}</li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

function MoreActions({
  collections,
  collection,
  onCollection,
  onPreReview,
  onReadAgain,
  reading,
}: {
  collections: string[];
  collection?: string;
  onCollection: (collection: string | undefined) => void;
  onPreReview?: () => void;
  onReadAgain: () => void;
  reading: boolean;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("More review actions")}
          data-slot="review-actions-menu"
        >
          <MoreHorizontal />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-52">
        <DropdownMenuItem
          onSelect={onPreReview}
          disabled={!onPreReview}
          data-slot="review-prereview-open"
        >
          <Sparkles />
          {t("AI pre-review…")}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={onReadAgain} disabled={reading} data-slot="review-refresh">
          <RefreshCw />
          {t("Refresh")}
        </DropdownMenuItem>
        {(collections.length > 1 || collection) && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuLabel className="text-xs text-muted-foreground">
              {t("Collection")}
            </DropdownMenuLabel>
            <DropdownMenuRadioGroup
              value={collection ?? ""}
              onValueChange={(c) => onCollection(c || undefined)}
              data-slot="review-collection-filter"
            >
              <DropdownMenuRadioItem value="">{t("All collections")}</DropdownMenuRadioItem>
              {collections.map((c) => (
                <DropdownMenuRadioItem key={c} value={c}>
                  <span translate="no">{c}</span>
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
