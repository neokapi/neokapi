// Decide for a project: each suggestion waiting for a person as one question,
// with the evidence as its options (page-patterns "List and detail").
//
// The list holds one row per suggestion: its kind, the wording it is about,
// and how many forms, words or blocks it covers. The detail pane asks the
// question `kapi rules` asks (host/rules_decide.go): the forms of a name with
// the blocks and files that write each, the most used first, and Other… for a
// form of the person's own; or the two sides of a disagreement, each with what
// keeping it does. The pane's header holds the actions, and what keeping the
// picked option does is stated under the options, after the other forms of its
// words, which a keep adds to the rule unless the person takes them out. Below
// them each place a
// check then reports is read in its document, or the place the suggestion was
// seen in where nothing is reported, with who filed it.
//
// Keep, Not a rule and Later answer it; k, n and l do the same, and the
// option numbers pick an option. A question can be read before the texts it
// changes are counted (counts): it stands there at once with the place it was
// seen in, and a disagreement waits for the count or for a side to be picked
// before it can be kept. An answer is recorded at once through
// onAnswer, and the next question is selected. Without onAnswer the pane draws
// the question and its evidence and no way to answer it.
//
// On a host that assigns questions (onAssign), each row ends with the member
// it is assigned to, the detail pane holds a picker of the members, and the
// header holds an Assigned to me filter. Later leaves the assignment as it is.

import { useId, useMemo, useRef, useState } from "react";
import { FileText, Loader2, X } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Badge,
  Button,
  EmptyState,
  ErrorNotice,
  Input,
  KindIcon,
  ListDetail,
  ListDetailGroup,
  ListDetailItem,
  ListDetailList,
  ListDetailPane,
  ListDetailShape,
  PageContainer,
  PageHeader,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SimpleTooltip,
  Skeleton,
  Toggle,
  When,
  cn,
  useListNavigation,
  type DigestKind,
} from "@neokapi/ui-primitives";
import { PassagePlaces, type PassageRead } from "@neokapi/ui-primitives/passage";
import type { PassageAddress, PassageMarkKind } from "@neokapi/contract-types";
import { decisionKey, withCounts, type DecideCounts } from "./counts";
import { DecisionBar, isPageKey, isSubmitKey, usePageKeys } from "./DecisionBar";
import { RecordedBy, unnamedMember } from "./RecordedBy";
import { opens, type ScreenNavigation } from "./port";
import { shown } from "@neokapi/kapi-format";
import type {
  ContextActor,
  FormAnswer,
  FormOffer,
  KeepAsked,
  RuleAnswer,
  RuleConsequence,
  RuleDecideResult,
  RuleDecision,
  RuleOffer,
  RuleOption,
  RulesDecideView,
  ScreenMember,
  VoiceQuestion,
} from "./types";
import { DecideShape } from "./shapes";

/** The option a keep takes: one of the options, or a form the person typed. */
export type DecidePick = ({ option: number } | { other: string }) & {
  /** The offered forms that the person took out, by the form. */
  without?: readonly string[];
};

/**
 * The question an Overview row opens on. The row's key is its group and its item's
 * id (`suggested:<id>`, `conflict:<id>`), and the id is a suggestion's own or
 * one side's of a disagreement.
 */
export function decisionForRow(
  decisions: readonly RuleDecision[],
  rowKey: string | undefined,
): RuleDecision | undefined {
  if (!rowKey) return undefined;
  const at = rowKey.indexOf(":");
  const id = at === -1 ? rowKey : rowKey.slice(at + 1);
  return decisions.find((d) => d.id === id || d.options.some((o) => o.id === id));
}

/**
 * The arguments an answer is recorded with: the id it names, the form a kept
 * name writes, and the revision of a change to a voice that a keep accepts. A
 * keep on a disagreement names the side it chooses; every other answer on one
 * names its first side, which reaches all of them.
 */
export function answerArgs(
  d: RuleDecision,
  answer: RuleAnswer,
  pick: DecidePick,
): { id: string; form: string; revision?: string } {
  if (d.kind === "disagreement") {
    const side = answer === "keep" && "option" in pick ? d.options[pick.option] : d.options[0];
    return { id: side?.id ?? "", form: "" };
  }
  if (answer === "keep" && d.voice) {
    return { id: d.id ?? "", form: "", revision: d.voice.revision };
  }
  if (answer !== "keep" || d.kind !== "name") return { id: d.id ?? "", form: "" };
  const form = "other" in pick ? pick.other.trim() : (d.options[pick.option]?.form ?? "");
  return { id: d.id ?? "", form };
}

/** No option picked. */
const NO_OPTION = -1;

/**
 * The option a keep takes until the person picks one: the form the suggestion
 * names, or the side the files use most. Which side that is, is not known
 * before the texts are counted.
 */
const defaultPick = (d: RuleDecision): DecidePick => ({
  option: d.uncounted && d.kind === "disagreement" ? NO_OPTION : d.chosen,
});

/**
 * Whether a question can be kept as it is picked: a form is typed, a side is
 * picked, and no change is refused.
 */
function mayKeep(d: RuleDecision, pick: DecidePick): boolean {
  if (d.voice?.refused) return false;
  if ("other" in pick) return !!pick.other.trim();
  return d.kind !== "disagreement" || pick.option in d.options;
}

/**
 * Record an answer with what the person decided about the forms they were
 * shown, for a keep of a rule that offers any.
 */
function recordWith<T>(
  record: (d: RuleDecision, answer: RuleAnswer, pick: DecidePick, forms?: FormAnswer) => T,
  d: RuleDecision,
  answer: RuleAnswer,
  pick: DecidePick,
  read?: KeepConsequence,
): T {
  const forms = answer === "keep" ? formAnswer(outcomeOf(d, pick, read)) : undefined;
  return forms ? record(d, answer, pick, forms) : record(d, answer, pick);
}

/** The kind mark a question's row takes. */
function decisionKind(d: RuleDecision): DigestKind {
  if (d.kind === "disagreement") return "conflict";
  // A voice says how the project writes, as a note does.
  return d.kind === "voice" ? "note" : d.kind;
}

/**
 * What a keep does that its question does not state: "failed" when that could
 * not be read, and undefined until it is.
 */
type KeepConsequence = (asked: KeepAsked) => RuleConsequence | "failed" | undefined;

/** What a keep of a pick does, as far as it is known. */
interface Outcome {
  /** The forms offered with the pick, and the ones the person left in. */
  also?: RuleOffer;
  left: FormOffer[];
  /** What a check then reports. */
  kept?: Partial<RuleConsequence>;
  /** How the count of that stands, while it is not known. */
  count?: CountStatus;
  /** What to read to know it. */
  asked?: KeepAsked;
}

/**
 * The outcome of a pick. A keep takes the offered forms that are shown, so what
 * it does is stated with them. A question states it for the words alone and for
 * all the forms; for some of them, and for a typed form, `read` has it.
 */
function outcomeOf(d: RuleDecision, pick: DecidePick, read?: KeepConsequence): Outcome {
  let id = d.id ?? "";
  let form = "";
  let alone: Partial<RuleConsequence> & { also?: RuleOffer };
  let asked: KeepAsked | undefined;
  if ("other" in pick) {
    form = pick.other.trim();
    if (!form) return { left: [] };
    asked = { id, form };
    const answered = read?.(asked);
    if (!answered) return { left: [], asked, count: read && "counting" };
    if (answered === "failed") return { left: [], asked, count: "failed" };
    alone = answered;
  } else {
    const option = d.options[pick.option];
    if (d.options.length > 0 && !option) return { left: [] };
    id = option?.id ?? id;
    form = option?.form ?? "";
    alone = option ?? d;
  }
  const { also } = alone;
  if (!also) return { left: [], kept: alone, asked };
  const left = also.forms.filter((f) => !pick.without?.includes(f.form));
  if (left.length === also.forms.length) return { also, left, kept: also, asked };
  if (left.length === 0) return { also, left, kept: alone, asked };
  asked = { id, form, word_forms: left };
  const some = read?.(asked);
  if (some && some !== "failed") return { also, left, kept: some, asked };
  return { also, left, asked, count: some ?? (read && "counting") };
}

/** The answer a keep gives about the forms that are shown with its pick. */
function formAnswer({ also, left }: Outcome): FormAnswer | undefined {
  if (!also) return undefined;
  return left.length < also.forms.length ? { word_forms: left, exact: true } : { word_forms: left };
}

/** The name a person is shown by, where the host knows one. */
type NameOf = (who: ContextActor) => string | undefined;

/** Who holds a question: the member's id and name, and whether it is the reader. */
interface Held {
  id: string | null;
  name?: string;
  mine: boolean;
}

/** The value the picker gives a question assigned to no one. */
const NOBODY = "nobody";

/** The value the picker gives an assignee it knows by name alone. */
const HELD = "held";

/**
 * Who holds a question: the member an assignment made on this screen names,
 * or else the assignee the view carries. The reader holds it when its member
 * id is the reader's, or, with no id to match, when it names a person with no name.
 */
function heldBy(
  d: RuleDecision,
  local: string | null | undefined,
  members: readonly ScreenMember[],
  nameOf: NameOf | undefined,
): Held {
  if (local !== undefined) {
    if (local === null) return { id: null, mine: false };
    const m = members.find((x) => x.id === local);
    return { id: local, name: m?.name || unnamedMember(), mine: !!m?.me };
  }
  const who = d.assignee;
  if (!who) return { id: null, mine: false };
  const me = members.find((m) => m.me)?.id;
  const mine = d.assignee_id ? d.assignee_id === me : !who.name;
  const id = d.assignee_id ?? (mine ? (me ?? null) : null);
  const name =
    nameOf?.(who) ||
    who.name ||
    (mine ? t("You", "the reader, as a question's assignee") : unnamedMember());
  return { id, name, mine };
}

export interface DecideViewProps extends ScreenNavigation {
  /** The questions, null while the first read is in flight. */
  view: RulesDecideView | null;
  /** Reads a place in its document. Another function reads the place on screen again. */
  passage: PassageRead;
  loading?: boolean;
  error?: unknown;
  /** The Overview row to open on (`suggested:<id>`, `conflict:<id>`). */
  defaultSelected?: string;
  /** Take the keyboard. */
  keyboard?: boolean;
  /**
   * Record an answer. A rejection puts the question back and says so, as does
   * a result that names whose change still waits (proposed_by). Absent, the
   * pane draws no Keep, Not a rule or Later. `forms` is there for a keep whose
   * pick showed other forms of its words.
   */
  onAnswer?: (
    d: RuleDecision,
    answer: RuleAnswer,
    pick: DecidePick,
    forms?: FormAnswer,
  ) => Promise<RuleDecideResult | null | undefined>;
  /** The counts of the questions `view` holds uncounted. */
  counts?: DecideCounts;
  /** What a keep does that its question does not state. Absent, nothing is stated for one. */
  keepConsequence?: KeepConsequence;
  /** Report such a keep, so what it does can be read. */
  onAsk?: (asked: KeepAsked) => void;
  /** The name a person is shown by. Absent, a person with no name is "you". */
  nameOf?: NameOf;
  /**
   * Assign a question to a member, or to no one. A rejection puts the
   * assignment back and says so. Absent, no assignment is drawn.
   */
  onAssign?: (d: RuleDecision, userId: string | null) => Promise<unknown>;
  /** The members the picker offers. */
  members?: readonly ScreenMember[];
  /** Open with the list narrowed to the questions assigned to the reader. */
  defaultAssignedToMe?: boolean;
  /**
   * Whether the members are being read. Until they are, which questions are
   * the reader's is not known: the narrowed list waits and the filter is off.
   */
  membersLoading?: boolean;
  /** The members could not be read: every question is shown and the filter is off. */
  membersFailed?: boolean;
}

export function DecideView({
  view,
  passage,
  loading,
  error,
  defaultSelected,
  keyboard = true,
  counts,
  onAnswer,
  keepConsequence,
  onAsk,
  nameOf,
  onAssign,
  members = [],
  defaultAssignedToMe = false,
  membersLoading = false,
  membersFailed = false,
  navigate,
  canNavigate,
}: DecideViewProps) {
  const screenNav: ScreenNavigation = { navigate, canNavigate };
  const onOpenOverview = opens(screenNav, { kind: "overview" })
    ? () => navigate({ kind: "overview" })
    : undefined;
  // Questions answered on this screen, until the view is read again.
  const [answered, setAnswered] = useState<{ of: RulesDecideView | null; keys: Set<string> }>({
    of: null,
    keys: new Set(),
  });
  const gone = answered.of === view ? answered.keys : new Set<string>();
  // Questions left for later, until the page is opened again: later records
  // nothing, so every read of the view still holds them.
  const [later, setLater] = useState<ReadonlySet<string>>(() => new Set());
  const decisions = useMemo(
    () =>
      (view?.decisions ?? [])
        .filter((d) => !gone.has(decisionKey(d)) && !later.has(decisionKey(d)))
        .map((d) => withCounts(d, counts?.view ?? null)),
    [view, counts?.view, gone, later],
  );
  const waiting = (view?.decisions ?? []).filter((d) => later.has(decisionKey(d))).length;

  // Assignments made on this screen, by question key, until the view is read again.
  const [assigned, setAssigned] = useState<{
    of: RulesDecideView | null;
    keys: Record<string, string | null>;
  }>({ of: null, keys: {} });
  const local = assigned.of === view ? assigned.keys : {};
  const held = (d: RuleDecision): Held => {
    const key = decisionKey(d);
    return heldBy(d, key in local ? local[key] : undefined, members, nameOf);
  };
  const [mineOnly, setMineOnly] = useState(defaultAssignedToMe && !!onAssign);
  // Which questions are the reader's is known once the members are read.
  const knowsMine = !!onAssign && !membersLoading && !membersFailed;
  const narrowed = !!onAssign && mineOnly && !membersFailed;
  const mine = knowsMine ? decisions.filter((d) => held(d).mine) : [];
  const shown = narrowed ? mine : decisions;

  const opened = decisionForRow(shown, defaultSelected);
  const [chosen, setChosen] = useState<string | null>(opened ? decisionKey(opened) : null);
  const selected =
    shown.find((d) => decisionKey(d) === chosen) ??
    (chosen === null ? (opened ?? shown[0]) : shown[0]);
  const selectedKey = selected ? decisionKey(selected) : null;
  // A document opens at the block, when the host opens it.
  const onOpenDocument = opens(screenNav, { kind: "reader", path: "" })
    ? (at: PassageAddress) => {
        const { doc, block } = at;
        const id = selected?.id ?? selected?.options[0]?.id;
        navigate({
          kind: "reader",
          path: doc,
          at,
          ...(block ? { block } : {}),
          ...(id ? { from: `suggested:${id}` } : {}),
        });
      }
    : undefined;

  // The option picked on each question, by its key, until it is answered.
  const [picks, setPicks] = useState<Record<string, DecidePick>>({});
  const pick: DecidePick = (selectedKey && picks[selectedKey]) ||
    (selected && defaultPick(selected)) || { option: NO_OPTION };
  const setPick = (p: DecidePick) => {
    if (selectedKey) setPicks((all) => ({ ...all, [selectedKey]: p }));
    const asked = selected && outcomeOf(selected, p, keepConsequence).asked;
    if (asked) onAsk?.(asked);
  };

  // An answer the host did not record, drawn in its question's pane with the
  // host's reason, such as a permission the member lacks for that subject.
  const [failure, setFailure] = useState<{ key: string; error: unknown } | null>(null);
  // The question whose last answer stands as a suggestion, because a
  // teammate's change to it still waits for a reviewer.
  const [suggested, setSuggested] = useState<string | null>(null);
  const answer = (a: RuleAnswer) => {
    if (!selected || !onAnswer) return;
    if (a === "keep" && !mayKeep(selected, pick)) return;
    const key = decisionKey(selected);
    const at = shown.indexOf(selected);
    const next = shown[at + 1] ?? shown[at - 1];
    if (a === "later") setLater((s) => new Set([...s, key]));
    else setAnswered({ of: view, keys: new Set([...gone, key]) });
    setChosen(next ? decisionKey(next) : null);
    setFailure(null);
    setSuggested(null);
    const putBack = () => {
      const without = (s: ReadonlySet<string>) => new Set([...s].filter((k) => k !== key));
      setLater(without);
      setAnswered((s) => ({ ...s, keys: without(s.keys) }));
      setChosen(key);
    };
    recordWith(onAnswer, selected, a, pick, keepConsequence).then(
      (result) => {
        if (!result?.proposed_by?.length) return;
        setSuggested(key);
        putBack();
      },
      (err: unknown) => {
        setFailure({ key, error: err });
        putBack();
      },
    );
  };

  const [assignFailure, setAssignFailure] = useState<{ key: string; error: unknown } | null>(null);
  const assign = (d: RuleDecision, userId: string | null) => {
    if (!onAssign) return;
    const key = decisionKey(d);
    setAssigned({ of: view, keys: { ...local, [key]: userId } });
    setAssignFailure(null);
    onAssign(d, userId).catch((err: unknown) => {
      setAssignFailure({ key, error: err });
      setAssigned((s) => {
        const keys = { ...s.keys };
        delete keys[key];
        return { ...s, keys };
      });
    });
  };

  const nav = useListNavigation({
    ids: shown.map(decisionKey),
    selectedId: selectedKey,
    onSelect: setChosen,
  });
  const otherField = useRef<HTMLInputElement>(null);

  // The page's keys. It listens in the capture phase, so k keeps rather than
  // moving the list's selection up.
  const onKey = (e: KeyboardEvent) => {
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return;
    const el = e.target instanceof Element ? e.target : null;
    if (
      el?.closest(
        'input, textarea, select, [contenteditable="true"], [role="dialog"], [role="menu"]',
      )
    ) {
      return;
    }
    if (!selected) return;
    let acted = true;
    switch (e.key) {
      case "k":
      case "n":
      case "l":
        // A key that is held answers one question.
        if (!onAnswer) acted = false;
        else if (!e.repeat) answer(e.key === "k" ? "keep" : e.key === "n" ? "drop" : "later");
        break;
      case "ArrowDown":
      case "ArrowUp":
      case "j":
        acted = nav.handleKey(e);
        break;
      default: {
        const n = /^[1-9]$/.test(e.key) ? Number(e.key) : 0;
        if (n >= 1 && n <= selected.options.length) setPick({ option: n - 1 });
        else if (n === selected.options.length + 1 && selected.other && onAnswer) {
          setPick({ other: "other" in pick ? pick.other : "" });
          otherField.current?.focus();
        } else acted = false;
      }
    }
    if (acted) e.preventDefault();
  };
  usePageKeys(onKey, keyboard, true);

  const header = view && (
    <PageHeader
      help="decide"
      className="mb-0 shrink-0 px-6 pt-5 pb-3"
      title={t("Suggestions", "the title of the page that asks about each suggestion")}
      // With nothing waiting, the empty state states the kept count.
      subtitle={
        decisions.length > 0 ? (
          <span data-slot="decide-counts" className="tabular-nums">
            {t("{open} to decide · {kept} kept", "the Decide page's counts", {
              open: decisions.length,
              kept: view.rules,
            })}
          </span>
        ) : undefined
      }
      actions={
        onAssign &&
        decisions.length > 0 && (
          <Toggle
            size="sm"
            variant="outline"
            data-slot="decide-mine"
            pressed={narrowed}
            disabled={!knowsMine}
            onPressedChange={setMineOnly}
          >
            {t("Assigned to me")}
            {knowsMine && <span className="tabular-nums text-muted-foreground">{mine.length}</span>}
          </Toggle>
        )
      }
    />
  );

  if (error) {
    return (
      <div className="p-6">
        <ErrorNotice error={error} title={t("The questions could not be read")} />
      </div>
    );
  }
  if (!view) {
    return loading ? <DecideShape /> : null;
  }

  return (
    // Every wording here is content, which a host's session recording masks.
    <div data-slot="decide" data-sensitive="" className="flex h-full min-h-0 flex-col">
      {header}
      <div className="min-h-0 flex-1 border-t border-border">
        {decisions.length === 0 ? (
          <PageContainer width="narrow" data-slot="decide-empty">
            <EmptyState
              title={t("Nothing to decide.")}
              description={
                waiting > 0
                  ? t(
                      "{count, plural, one {# rule kept} other {# rules kept}} · {later} left for later",
                      "the empty Decide page",
                      { count: view.rules, later: waiting },
                    )
                  : t(
                      "{count, plural, one {# rule kept} other {# rules kept}}",
                      "the empty Decide page",
                      { count: view.rules },
                    )
              }
              action={
                onOpenOverview && (
                  <Button
                    size="sm"
                    variant="outline"
                    data-slot="decide-open-map"
                    onClick={onOpenOverview}
                  >
                    Open the Overview
                  </Button>
                )
              }
            />
          </PageContainer>
        ) : narrowed && membersLoading ? (
          <div className="h-full" data-slot="decide-mine-loading">
            <ListDetailShape />
          </div>
        ) : shown.length === 0 ? (
          <PageContainer width="narrow" data-slot="decide-mine-empty">
            <EmptyState
              title={t("Nothing assigned to you.")}
              action={
                <Button size="sm" variant="outline" onClick={() => setMineOnly(false)}>
                  Show every question
                </Button>
              }
            />
          </PageContainer>
        ) : (
          <ListDetail
            list={
              <ListDetailList
                selectedId={selectedKey}
                onSelect={setChosen}
                aria-label={t("Suggestions to decide")}
              >
                {onAssign && (
                  <ListDetailGroup
                    data-slot="decide-columns"
                    label={t("Suggestions")}
                    count={t("Assigned to")}
                  />
                )}
                {shown.map((d) => (
                  <DecideRow
                    key={decisionKey(d)}
                    decision={d}
                    held={onAssign ? held(d) : undefined}
                  />
                ))}
              </ListDetailList>
            }
            detail={
              selected && (
                <Question
                  key={selectedKey}
                  decision={selected}
                  pick={pick}
                  onPick={setPick}
                  onAnswer={onAnswer ? answer : undefined}
                  counts={counts}
                  keepConsequence={keepConsequence}
                  otherField={otherField}
                  passage={passage}
                  onOpenDocument={onOpenDocument}
                  nameOf={nameOf}
                  keys={DECIDE_KEYS}
                  failure={failure?.key === selectedKey ? failure.error : undefined}
                  suggested={suggested === selectedKey}
                  assignee={
                    onAssign && (
                      <AssigneePicker
                        held={held(selected)}
                        members={members}
                        onAssign={(userId) => assign(selected, userId)}
                        failure={
                          assignFailure?.key === selectedKey ? assignFailure.error : undefined
                        }
                      />
                    )
                  }
                />
              )
            }
          />
        )}
      </div>
    </div>
  );
}

/**
 * One row of the list: the kind, the wording, and how much it covers, and on
 * a host that assigns questions the member who holds it, or a dash.
 */
function DecideRow({ decision: d, held }: { decision: RuleDecision; held?: Held }) {
  return (
    <ListDetailItem
      id={decisionKey(d)}
      data-slot="decide-item"
      data-id={d.id ?? d.options[0]?.id}
      data-kind={d.kind}
      leading={<KindIcon kind={decisionKind(d)} />}
      trailing={
        <>
          <RowMeta decision={d} />
          {held && (
            <span
              data-slot="decide-assignee"
              data-mine={held.mine || undefined}
              className="w-24 truncate text-right text-[11px] text-muted-foreground"
              title={held.name}
              translate="no"
            >
              {held.id === null && !held.name ? (
                <span aria-label={t("Nobody", "no member holds the question")}>–</span>
              ) : (
                held.name
              )}
            </span>
          )}
        </>
      }
    >
      <span translate="no">{shown(d.label || d.seen?.quote || d.sentence)}</span>
    </ListDetailItem>
  );
}

/** How much a question covers, as the muted count at the end of its row. */
function RowMeta({ decision: d }: { decision: RuleDecision }) {
  let text: string | undefined;
  if (d.kind === "name" && d.options.length > 0) {
    text = t("{count, plural, one {# form} other {# forms}}", "a Decide row", {
      count: d.options.length,
    });
  } else if (d.kind === "word" && d.avoided > 0) {
    text = t("{count, plural, one {# word} other {# words}}", "a Decide row", {
      count: d.avoided,
    });
  } else if (d.kind === "disagreement" && d.options.length > 0) {
    const total = d.options.reduce((n, o) => n + o.blocks, 0);
    const lead = d.options[d.chosen]?.blocks ?? 0;
    if (total > 0) {
      return (
        <SimpleTooltip
          content={t("{lead} of {total} blocks write what the leading side keeps", {
            lead,
            total,
          })}
        >
          <span className="text-[11px] text-muted-foreground tabular-nums">
            {t("{lead} of {total, plural, one {# block} other {# blocks}}", "a Decide row", {
              lead,
              total,
            })}
          </span>
        </SimpleTooltip>
      );
    }
  }
  if (!text) return null;
  return <span className="text-[11px] text-muted-foreground tabular-nums">{text}</span>;
}

/**
 * The question is about the words the place names. What else is recorded about
 * the text would compete with them, and a checkout checks the document to find it.
 */
const NO_MARKS: PassageMarkKind[] = [];

/**
 * What a suggested edit changes in a voice, one field per row: the field, how
 * the voice reads now, and how it reads once the change is accepted.
 */
function VoiceChanges({ voice }: { voice: VoiceQuestion }) {
  if (voice.changes.length === 0) return null;
  // A voice the edit adds has nothing to read before it.
  const now = voice.changes.some((c) => c.from);
  return (
    <div data-slot="decide-voice" className="space-y-1">
      <table className="w-full table-fixed text-sm">
        <thead>
          <tr className="text-left text-xs text-muted-foreground">
            <th scope="col" className="w-1/4 py-1 pr-3 font-medium">
              {t("Field", "a field of a voice")}
            </th>
            {now && (
              <th scope="col" className="py-1 pr-3 font-medium">
                {t("Now", "how a voice reads before a change")}
              </th>
            )}
            <th scope="col" className="py-1 font-medium">
              {t("With the change", "how a voice reads after a change")}
            </th>
          </tr>
        </thead>
        <tbody>
          {voice.changes.map((c) => (
            <tr key={c.field} data-slot="decide-voice-change" className="border-t align-top">
              <th
                scope="row"
                className="py-1.5 pr-3 text-left font-mono text-xs font-normal break-words"
                translate="no"
              >
                {shown(c.field)}
              </th>
              {now && (
                <td className="py-1.5 pr-3 text-muted-foreground">
                  <VoiceValue text={c.from} />
                </td>
              )}
              <td className="py-1.5">
                <VoiceValue text={c.to} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {!!voice.omitted && (
        <p className="text-xs text-muted-foreground">
          {t("{count, plural, one {# more field changes.} other {# more fields change.}}", {
            count: voice.omitted,
          })}
        </p>
      )}
    </div>
  );
}

/** The length and the lines past which a value is folded. */
const LONG_VALUE = 240;
const LONG_LINES = 4;

/** One value of a voice, whole. A long one is folded until it is opened. */
function VoiceValue({ text }: { text?: string }) {
  const [open, setOpen] = useState(false);
  if (!text) {
    return (
      <span className="text-muted-foreground italic">
        {t("nothing", "a field of a voice that is empty")}
      </span>
    );
  }
  const long = text.length > LONG_VALUE || text.split("\n").length > LONG_LINES;
  return (
    <>
      <div
        className={cn("break-words whitespace-pre-wrap", long && !open && "line-clamp-4")}
        translate="no"
      >
        {shown(text)}
      </div>
      {long && (
        <button
          type="button"
          data-slot="decide-voice-unfold"
          aria-expanded={open}
          className="text-xs font-medium text-primary hover:underline"
          onClick={() => setOpen(!open)}
        >
          {open ? t("Show less") : t("Show all")}
        </button>
      )}
    </>
  );
}

interface QuestionProps {
  decision: RuleDecision;
  pick: DecidePick;
  onPick: (pick: DecidePick) => void;
  /** Absent, the pane draws no actions and no Other…. */
  onAnswer?: (answer: RuleAnswer) => void;
  counts?: DecideCounts;
  keepConsequence?: KeepConsequence;
  otherField: React.RefObject<HTMLInputElement | null>;
  passage: PassageRead;
  /** Opens a document at a place in it, or undefined when the host opens none. */
  onOpenDocument?: (at: PassageAddress) => void;
  nameOf?: NameOf;
  /** Why the last answer to this question was not recorded. */
  failure?: unknown;
  /** The last answer stands as a suggestion beside a teammate's change. */
  suggested?: boolean;
  /** The picker of who holds the question, on a host that assigns questions. */
  assignee?: React.ReactNode;
  /** The key each answer takes. */
  keys: AnswerKeys;
  /** Take those keys: a page with a listener of its own leaves them. */
  keyboard?: boolean;
  /** An answer is being recorded. */
  busy?: boolean;
}

/** The key each answer takes. */
interface AnswerKeys {
  keep: string;
  drop: string;
  later: string;
}

/** The keys of the Decide page, whose list does not move on k. */
const DECIDE_KEYS: AnswerKeys = { keep: "k", drop: "n", later: "l" };

/** The keys every kind of item is decided with in the review queue. */
const QUEUE_KEYS: AnswerKeys = { keep: "a", drop: "r", later: "l" };

/** The detail pane: the question, its options, what keeping does, the actions and the evidence. */
function Question({
  decision: d,
  pick,
  onPick,
  onAnswer,
  counts,
  keepConsequence,
  otherField,
  passage,
  onOpenDocument,
  nameOf,
  failure,
  suggested,
  assignee,
  keys,
  keyboard = false,
  busy,
}: QuestionProps) {
  const disagreement = d.kind === "disagreement";
  // A typed form is only ever kept, so a pane that keeps nothing takes none.
  const takesOther = d.other && !!onAnswer;
  const other = "other" in pick ? pick.other : null;
  // What a keep of the picked option does, and where a check then reports it.
  const outcome = outcomeOf(d, pick, keepConsequence);
  const { kept } = outcome;
  // How the counts stand, until they are there: those of the question's own
  // options, and the one behind the picked form.
  const waiting = counts?.status === "reading" ? "counting" : "failed";
  const uncounted: CountStatus | undefined = d.uncounted ? waiting : undefined;
  const count = other === null ? (uncounted ?? outcome.count) : outcome.count;
  // A disagreement states what keeping each side does on the side itself.
  const consequence = disagreement ? undefined : kept?.consequence;
  const consequenceId = useId();
  const reported = kept?.reported?.places ?? [];
  const places = reported.length > 0 ? reported : d.seen_at ? [d.seen_at] : [];

  return (
    <ListDetailPane
      data-slot="decide-question"
      data-id={d.id ?? d.options[0]?.id}
      className="*:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          data-slot="decide-actions"
          title={<span data-slot="decide-question-text">{shown(d.question)}</span>}
          meta={
            d.kind === "disagreement" ? (
              d.reason && <span data-slot="decide-reason">{d.reason}</span>
            ) : (
              <SuggestedBy decision={d} nameOf={nameOf} />
            )
          }
          busy={busy}
          keyboard={keyboard}
          actions={
            onAnswer && [
              {
                id: "decide-keep",
                label: d.voice
                  ? t("Accept", "take a suggested change to a voice")
                  : t("Keep", "answer a suggestion"),
                role: "confirm",
                shortcut: keys.keep,
                describedBy: consequence || count ? consequenceId : undefined,
                disabled: !mayKeep(d, pick),
                onAct: () => onAnswer("keep"),
              },
              {
                id: "decide-drop",
                label: d.voice
                  ? t("Leave it as it is", "set a suggested change to a voice aside")
                  : t("Not a rule", "answer a suggestion"),
                role: "refuse",
                shortcut: keys.drop,
                onAct: () => onAnswer("drop"),
              },
              {
                id: "decide-later",
                label: t("Later", "answer a suggestion"),
                role: "other",
                shortcut: keys.later,
                onAct: () => onAnswer("later"),
              },
            ]
          }
        />
      }
    >
      {d.voice && <VoiceChanges key={d.voice.revision} voice={d.voice} />}
      {/* The changes say more than the sentence that sums them up. */}
      {d.options.length === 0 && (!d.voice || d.voice.missing) && (
        <p data-slot="decide-sentence" className="text-sm">
          {shown(d.sentence)}
        </p>
      )}
      {(d.options.length > 0 || takesOther) && (
        <div role="radiogroup" aria-label={shown(d.question)} className="flex flex-col gap-1">
          {d.options.map((o, i) => (
            <OptionRow
              key={o.id ?? o.form ?? i}
              option={o}
              index={i}
              count={uncounted}
              disagreement={disagreement}
              picked={"option" in pick && pick.option === i}
              consequence={
                "option" in pick && pick.option === i
                  ? kept?.consequence
                  : (o.also ?? o).consequence
              }
              onPick={() => onPick({ option: i })}
              nameOf={nameOf}
            />
          ))}
          {takesOther && (
            <div
              data-slot="decide-other"
              className={cn(
                "grid grid-cols-[1.5rem_minmax(0,1fr)] items-center gap-2 rounded-md border px-2 py-1.5",
                other !== null ? "border-primary bg-primary/5" : "border-transparent",
              )}
            >
              <OptionNumber n={d.options.length + 1} />
              <Input
                ref={otherField}
                value={other ?? ""}
                placeholder={t("Other…")}
                onFocus={() => other === null && onPick({ other: "" })}
                onChange={(e) => onPick({ other: e.target.value })}
                onKeyDown={(e) => {
                  if (isSubmitKey(e)) {
                    e.preventDefault();
                    if (!busy) onAnswer?.("keep");
                  } else if (e.key === "Escape") {
                    e.preventDefault();
                    onPick(defaultPick(d));
                    e.currentTarget.blur();
                  }
                }}
                className="h-8 max-w-64 font-mono"
                translate="no"
                aria-label={t("Form to write")}
              />
            </div>
          )}
        </div>
      )}
      <OfferedForms outcome={outcome} pick={pick} onPick={onAnswer && onPick} />
      {count ? (
        <CountState
          id={consequenceId}
          status={count}
          // Which side the texts use most is what picks one.
          pickToGoOn={!!onAnswer && !mayKeep(d, pick)}
          onAgain={uncounted && counts?.again}
        />
      ) : (
        consequence && (
          <p id={consequenceId} data-slot="decide-consequence" className="text-sm font-medium">
            {shown(consequence)}
          </p>
        )
      )}
      <ProposedBy who={d.proposed_by} nameOf={nameOf} />
      {suggested && (
        <p role="status" data-slot="decide-suggested" className="text-sm text-muted-foreground">
          {t(
            "Your answer is saved as a suggestion. A reviewer decides.",
            "an answer on Decide while a teammate's change to the rule waits for review",
          )}
        </p>
      )}
      {failure !== undefined && (
        <div data-slot="decide-refused">
          <ErrorNotice error={failure} title={t("The answer was not recorded")} />
        </div>
      )}
      {assignee}
      {places.length > 0 && (
        <PassagePlaces
          label={
            reported.length > 0
              ? t("What becomes a finding")
              : t("Where it was seen", "the place a suggestion was seen in")
          }
          places={places}
          total={kept?.reported?.blocks}
          read={passage}
          marks={NO_MARKS}
          // The question here is about a word, and not how far its text has come.
          showStatus={false}
          onOpenDocument={onOpenDocument}
          className="border-t border-border pt-3"
        />
      )}
      <Evidence
        decision={d}
        shown={reported.length === 0 && !!d.seen_at}
        onOpenDocument={onOpenDocument}
      />
    </ListDetailPane>
  );
}

/**
 * The other forms of the words the picked rule avoids, each with what to write
 * in its place. A keep takes the ones that are shown.
 */
function OfferedForms({
  outcome: { also, left },
  pick,
  onPick,
}: {
  outcome: Outcome;
  pick: DecidePick;
  /** Absent, no form can be taken out. */
  onPick?: (pick: DecidePick) => void;
}) {
  if (!also) return null;
  const { without = [], ...all } = pick;
  return (
    <div data-slot="decide-forms" className="flex flex-wrap items-center gap-1.5 text-sm">
      <span className="text-muted-foreground">
        {t("Also:", "before the other forms of the words a rule avoids")}
      </span>
      {left.map((f) => (
        <Badge key={f.form} variant="outline" data-slot="decide-form" className="gap-1 pr-1">
          <span translate="no">{shown(formText(f))}</span>
          {onPick && (
            <button
              type="button"
              aria-label={t("Leave out {form}", "a form of a word, on Suggestions", {
                form: f.form,
              })}
              onClick={() => onPick({ ...all, without: [...without, f.form] })}
              className="rounded-full p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X size={11} aria-hidden />
            </button>
          )}
        </Badge>
      ))}
      {onPick && left.length < also.forms.length && (
        <Button
          variant="link"
          size="xs"
          data-slot="decide-forms-undo"
          className="h-auto p-0"
          onClick={() => onPick(all)}
        >
          {t("Undo", "put back the forms that were left out")}
        </Button>
      )}
    </div>
  );
}

/** A form with what to write in its place, as `kapi rules` prints it. */
const formText = (f: FormOffer) => (f.replacement ? `${f.form} → ${f.replacement}` : f.form);

type CountStatus = "counting" | "failed";

/** What stands for the number of texts a keep changes while it is not known. */
function CountState({
  id,
  status,
  pickToGoOn,
  onAgain,
}: {
  id: string;
  status: CountStatus;
  /** No side is picked, which a keep waits for. */
  pickToGoOn: boolean;
  onAgain?: () => void;
}) {
  return (
    <div
      id={id}
      role="status"
      data-slot="decide-count-state"
      data-status={status}
      className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground"
    >
      {status === "counting" && (
        <Loader2 size={14} aria-hidden className="motion-safe:animate-spin" />
      )}
      <span>
        {status === "counting"
          ? t("Counting the blocks this changes…", "a suggestion, before its uses are counted")
          : t("The count failed. The number of blocks is unknown.")}
      </span>
      {pickToGoOn && <span>{t("Pick a side to go on without it.", "the count of blocks")}</span>}
      {status === "failed" && onAgain && (
        <Button variant="link" size="xs" className="h-auto p-0" onClick={onAgain}>
          Count again
        </Button>
      )}
    </div>
  );
}

export interface QuestionPaneProps {
  decision: RuleDecision;
  /** The counts, where `decision` is uncounted. */
  counts?: DecideCounts;
  /** Reads a place in its document. Another function reads the place on screen again. */
  passage: PassageRead;
  /** Record an answer. Absent, the pane draws the question and no way to answer it. */
  onAnswer?: (answer: RuleAnswer, pick: DecidePick, forms?: FormAnswer) => void;
  /** An answer is being recorded. */
  busy?: boolean;
  /** Why the last answer was not recorded. */
  failure?: unknown;
  /** The last answer stands as a suggestion beside a teammate's change. */
  suggested?: boolean;
  keepConsequence?: KeepConsequence;
  onAsk?: (asked: KeepAsked) => void;
  onOpenDocument?: (at: PassageAddress) => void;
  nameOf?: NameOf;
  /** Assign the question to a member, or to no one. Absent, no assignment is drawn. */
  onAssign?: (d: RuleDecision, userId: string | null) => Promise<unknown>;
  members?: readonly ScreenMember[];
  /** Take the keys: a keeps, r drops, l leaves it for later, and a number picks an option. */
  keyboard?: boolean;
}

/**
 * One question on its own, as the review queue shows it: the pane of Decide
 * without its list. Render it with the question's key, so an option picked on
 * one question is not carried to the next.
 */
export function QuestionPane({
  decision,
  counts,
  passage,
  onAnswer,
  busy,
  failure,
  suggested,
  keepConsequence,
  onAsk,
  onOpenDocument,
  nameOf,
  onAssign,
  members = [],
  keyboard = true,
}: QuestionPaneProps) {
  const d = withCounts(decision, counts?.view ?? null);
  // What the person picked, or null while the question's own pick stands.
  const [picked, setPick] = useState<DecidePick | null>(null);
  const pick = picked ?? defaultPick(d);
  const onPick = (p: DecidePick) => {
    setPick(p);
    const { asked } = outcomeOf(d, p, keepConsequence);
    if (asked) onAsk?.(asked);
  };
  const otherField = useRef<HTMLInputElement>(null);

  // An assignment made here, until the question is read again with it.
  const [assigned, setAssigned] = useState<{ of: RuleDecision; to: string | null }>();
  const [assignFailure, setAssignFailure] = useState<unknown>();
  const assign = (userId: string | null) => {
    setAssigned({ of: decision, to: userId });
    setAssignFailure(undefined);
    onAssign?.(d, userId).catch((err: unknown) => {
      setAssignFailure(err);
      setAssigned(undefined);
    });
  };

  const takesOther = d.other && !!onAnswer;
  const onKey = (e: KeyboardEvent) => {
    const n = /^[1-9]$/.test(e.key) && isPageKey(e) ? Number(e.key) : 0;
    if (n >= 1 && n <= d.options.length) onPick({ option: n - 1 });
    else if (n === d.options.length + 1 && takesOther) {
      onPick({ other: "other" in pick ? pick.other : "" });
      otherField.current?.focus();
    } else return;
    e.preventDefault();
  };
  usePageKeys(onKey, keyboard);

  return (
    <Question
      decision={d}
      pick={pick}
      onPick={onPick}
      onAnswer={
        onAnswer &&
        ((answer) => {
          if (busy || (answer === "keep" && !mayKeep(d, pick))) return;
          recordWith((_, ...args) => onAnswer(...args), d, answer, pick, keepConsequence);
        })
      }
      busy={busy}
      failure={failure}
      suggested={suggested}
      counts={counts}
      keepConsequence={keepConsequence}
      otherField={otherField}
      passage={passage}
      onOpenDocument={onOpenDocument}
      nameOf={nameOf}
      keys={QUEUE_KEYS}
      keyboard={keyboard}
      assignee={
        onAssign && (
          <AssigneePicker
            held={heldBy(d, assigned?.of === decision ? assigned.to : undefined, members, nameOf)}
            members={members}
            onAssign={assign}
            failure={assignFailure}
          />
        )
      }
    />
  );
}

/** One option: its number, the form or the side, and the blocks and files that write it. */
function OptionRow({
  option: o,
  index,
  count,
  disagreement,
  picked,
  consequence,
  onPick,
  nameOf,
}: {
  option: RuleOption;
  index: number;
  /** How the count of its uses stands, until it is there. */
  count?: CountStatus;
  disagreement: boolean;
  picked: boolean;
  /** What keeping the side does, for a disagreement. */
  consequence?: string;
  onPick: () => void;
  nameOf?: NameOf;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={picked}
      data-slot="decide-option"
      data-picked={picked || undefined}
      onClick={onPick}
      className={cn(
        "grid grid-cols-[1.5rem_minmax(0,1fr)_auto] items-center gap-2 rounded-md border px-2 py-1.5 text-left text-sm",
        picked ? "border-primary bg-primary/5" : "border-transparent hover:bg-muted",
      )}
    >
      <OptionNumber n={index + 1} />
      <span className="flex min-w-0 flex-col gap-0.5">
        <span className={cn("truncate", !disagreement && "font-mono")} translate="no">
          {shown((disagreement ? o.sentence : o.form) ?? "")}
        </span>
        {disagreement && !count && (
          <span data-slot="decide-side-consequence" className="text-[11px] text-muted-foreground">
            {shown(consequence ?? "")}
          </span>
        )}
        {disagreement && count === "counting" && <Skeleton className="my-0.5 h-3 max-w-72" />}
        <ProposedBy who={o.proposed_by} nameOf={nameOf} />
      </span>
      <span className="flex items-center gap-2 text-[11px] text-muted-foreground tabular-nums">
        {count === "counting" && <Skeleton className="h-3 w-20" />}
        {!count &&
          t(
            "{blocks, plural, one {# block} other {# blocks}} · {files, plural, one {# file} other {# files}}",
            "an option's uses on Decide",
            { blocks: o.blocks, files: o.files },
          )}
        {o.recorded_by && <RecordedBy who={o.recorded_by} nameOf={nameOf} />}
      </span>
    </button>
  );
}

/** The members who already decided on the suggestion, whose decision waits for approval. */
function ProposedBy({ who, nameOf }: { who?: ContextActor[]; nameOf?: NameOf }) {
  if (!who?.length) return null;
  return (
    <span
      data-slot="decide-proposed"
      className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] text-muted-foreground"
    >
      <>Proposed by</>
      {who.map((a, i) => (
        // A proposer is always a member, and two of them can have no name.
        <RecordedBy
          key={i}
          who={a.name ? a : { ...a, name: unnamedMember() }}
          nameOf={a.name ? nameOf : undefined}
        />
      ))}
    </span>
  );
}

/** An option's number, the key that picks it. */
function OptionNumber({ n }: { n: number }) {
  return (
    <kbd
      aria-hidden
      className="rounded border border-border text-center font-mono text-[10px] text-muted-foreground"
    >
      {n}
    </kbd>
  );
}

/** Why the place a suggestion was seen in cannot be shown. */
function lostSentence(lost: NonNullable<RuleDecision["seen_lost"]>, doc: string): string {
  switch (lost) {
    case "document":
      return t("{doc} is not part of the project's content.", { doc });
    case "text":
      return t("{doc} no longer contains this text.", { doc });
    case "several":
      return t("{doc} contains this text more than once, so the exact place is not known.", {
        doc,
      });
  }
}

/** Who filed the suggestion, how often, and when last. */
function SuggestedBy({ decision: d, nameOf }: { decision: RuleDecision; nameOf?: NameOf }) {
  const times = d.times ?? 1;
  return (
    <>
      <span data-slot="decide-recorded" className="inline-flex items-center gap-1.5">
        <>Suggested by</>
        <RecordedBy who={d.recorded_by} nameOf={nameOf} />
      </span>
      {times > 1 && (
        <>
          <span aria-hidden>·</span>
          <span data-slot="decide-times">
            {t("{count, plural, one {# time} other {# times}}", { count: times })}
          </span>
        </>
      )}
      {d.last_at && (
        <>
          <span aria-hidden>·</span>
          <When data-slot="decide-when" iso={d.last_at} relative />
        </>
      )}
    </>
  );
}

/**
 * The document the suggestion was seen in. Where its place there is not known,
 * the sentence is quoted and the reason stated.
 */
function Evidence({
  decision: d,
  shown,
  onOpenDocument,
}: {
  decision: RuleDecision;
  /** The place it was seen in is drawn above. */
  shown: boolean;
  onOpenDocument?: (at: PassageAddress) => void;
}) {
  const at = d.seen_at;
  const path = at?.doc ?? d.seen?.path;
  const quote = at ? undefined : d.seen?.quote;
  const file = path ? path.slice(path.lastIndexOf("/") + 1) : "";
  const opensFile = path && onOpenDocument && d.seen_lost !== "document";
  const seen = !shown && !!(quote || path);
  if (!seen && !d.seen_lost) {
    if (shown || d.kind === "disagreement") return null;
    return (
      <p data-slot="decide-no-place" className="text-sm text-muted-foreground">
        No document was named with this suggestion.
      </p>
    );
  }
  return (
    <div
      data-slot="decide-evidence"
      className="flex flex-wrap items-baseline gap-x-1.5 gap-y-1 border-t border-border pt-3 text-sm"
    >
      {seen && (
        <span className="text-[11px] text-muted-foreground">
          <>Seen in</>
        </span>
      )}
      {seen && quote && (
        <q data-slot="decide-quote" className="italic" translate="no">
          {quote}
        </q>
      )}
      {seen && quote && path && <span className="text-muted-foreground">·</span>}
      {seen &&
        path &&
        (opensFile ? (
          <button
            type="button"
            data-slot="decide-open-file"
            title={path}
            onClick={() => onOpenDocument(at ?? { doc: path })}
            className="inline-flex items-center gap-1 font-mono text-[11px] text-muted-foreground underline-offset-2 hover:text-foreground hover:underline focus-visible:text-foreground focus-visible:underline focus-visible:outline-none"
          >
            <FileText size={11} aria-hidden />
            <span translate="no">{file}</span>
          </button>
        ) : (
          <span className="font-mono text-[11px] text-muted-foreground" title={path} translate="no">
            {file}
          </span>
        ))}
      {d.seen_lost && (
        <p data-slot="decide-lost" className="basis-full text-[11px] text-muted-foreground">
          {lostSentence(d.seen_lost, file)}
        </p>
      )}
    </div>
  );
}

/** Who holds a question, as a picker of the members and Nobody. */
function AssigneePicker({
  held,
  members,
  onAssign,
  failure,
}: {
  held: Held;
  members: readonly ScreenMember[];
  onAssign: (userId: string | null) => void;
  /** Why the last assignment of this question was not recorded. */
  failure?: unknown;
}) {
  const value = held.id ?? (held.name ? HELD : NOBODY);
  // An assignee the members list does not hold (a former member) stays shown.
  const listed = held.id === null || members.some((m) => m.id === held.id);
  return (
    <div data-slot="decide-assign" className="flex flex-wrap items-center gap-2 text-sm">
      <span className="text-[11px] text-muted-foreground">
        <>Assigned to</>
      </span>
      <Select value={value} onValueChange={(v) => v !== HELD && onAssign(v === NOBODY ? null : v)}>
        <SelectTrigger size="sm" className="w-48" aria-label={t("Assigned to")}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={NOBODY}>{t("Nobody", "no member holds the question")}</SelectItem>
          {held.id === null && held.name && (
            <SelectItem value={HELD} disabled>
              <span translate="no">{held.name}</span>
            </SelectItem>
          )}
          {!listed && held.id && <SelectItem value={held.id}>{held.name}</SelectItem>}
          {members.map((m) => (
            <SelectItem key={m.id} value={m.id}>
              <span translate="no">{m.name || unnamedMember()}</span>
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {failure !== undefined && (
        <div data-slot="decide-assign-refused" className="basis-full">
          <ErrorNotice error={failure} title={t("The assignment was not recorded")} />
        </div>
      )}
    </div>
  );
}
