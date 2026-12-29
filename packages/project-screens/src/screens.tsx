// The three screens read through a ProjectScreensPort: each reads what it
// draws from the port, reads again when the port reports a change, and offers
// the actions the port implements. A host with a data layer of its own can
// draw the views directly instead.

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { DetailShape, ErrorNotice } from "@neokapi/ui-primitives";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import type { PassageAddress } from "@neokapi/contract-types";
import {
  DecideView,
  QuestionPane,
  answerArgs,
  decisionForRow,
  type DecidePick,
} from "./DecideView";
import { decisionKey, type DecideCounts } from "./counts";
import { OverviewView } from "./OverviewView";
import { KeptRulesView } from "./KeptRulesView";
import { OverviewShape } from "./shapes";
import type { OverviewPort, ProjectScreensPort, ScreenNavigation } from "./port";
import type {
  FormAnswer,
  KeepAsked,
  RuleAnswer,
  RuleConsequence,
  RuleDecision,
  RulesDecideView,
  ScreenMember,
} from "./types";

/** How long a typed form or a changed offer rests before what keeping it does is read. */
const OTHER_DEBOUNCE_MS = 250;

/** Starts its children anew for another port. */
export function PortScope({ port, children }: { port: ProjectScreensPort; children: ReactNode }) {
  const [scope, setScope] = useState({ port, version: 0 });
  if (scope.port !== port) {
    setScope({ port, version: scope.version + 1 });
  }
  return <Fragment key={scope.version}>{children}</Fragment>;
}

/** A read in flight. */
interface PortReading {
  /** What it reads changed since it started, so one more read follows it. */
  again: boolean;
  /** The screen recorded something since it started, so its answer is not drawn. */
  outdated: boolean;
}

/**
 * One read through the port: its answer, its error, and a way to read again.
 * It reads again when the port reports a change to what it reads, and when
 * `of` (what it reads, such as a path) changes.
 *
 * One read of an `of` is in flight at a time. However many changes the port
 * reports during a read, one more read follows it.
 */
export function usePortRead<T>(
  port: ProjectScreensPort,
  what: "overview" | "reader" | "decide",
  read: () => Promise<T>,
  of = "",
) {
  const [answer, setAnswer] = useState<{ data: T; of: string } | null>(null);
  const reading = useRef<PortReading | null>(null);
  const mounted = useRef(false);
  const [failed, setFailed] = useState<{ error: unknown; of: string } | null>(null);
  const readRef = useRef({ read, of });
  readRef.current = { read, of };
  const start = useCallback(() => {
    const current: PortReading = { again: false, outdated: false };
    reading.current = current;
    const { read, of } = readRef.current;
    const settle = (draw: () => void) => {
      // Another `of` or port is read by now, or the screen is gone.
      if (reading.current !== current) return;
      reading.current = null;
      if (!current.outdated) draw();
      if (current.again) start();
    };
    read().then(
      (data) =>
        settle(() => {
          setAnswer({ data, of });
          setFailed(null);
        }),
      (error: unknown) => settle(() => setFailed({ error, of })),
    );
  }, []);
  const reload = useCallback(() => {
    if (!mounted.current) return;
    if (!reading.current) return start();
    reading.current.again = true;
    reading.current.outdated = true;
  }, [start]);
  useEffect(() => {
    mounted.current = true;
    start();
    const unsubscribe = port.subscribe?.((changed) => {
      if (changed !== what) return;
      if (reading.current) reading.current.again = true;
      else start();
    });
    return () => {
      mounted.current = false;
      reading.current = null;
      unsubscribe?.();
    };
  }, [port, what, start, of]);
  return {
    data: answer?.data ?? null,
    /** Whether `data` is an earlier answer, to another `of`. */
    earlier: !!answer && answer.of !== of,
    error: failed?.of === of ? failed.error : null,
    reload,
  };
}

/** What a screen draws while its first read is in flight, or when it fails. */
function Pending({
  error,
  title,
  shape,
}: {
  error: unknown;
  title: string;
  /** The shape of the screen. */
  shape: ReactNode;
}) {
  if (!error) return shape;
  return (
    <div className="p-6">
      <ErrorNotice error={error} title={title} />
    </div>
  );
}

export interface OverviewScreenProps extends ScreenNavigation {
  port: OverviewPort;
  projectName: string;
}

/** The Overview, read through the port. */
export function OverviewScreen(props: OverviewScreenProps) {
  return (
    <PortScope port={props.port}>
      <OverviewContent {...props} />
    </PortScope>
  );
}

function OverviewContent({ port, projectName, ...rest }: OverviewScreenProps) {
  const { data, error } = usePortRead(port, "overview", () => port.overviewSummary());
  if (!data)
    return (
      <Pending error={error} title={t("The project could not be read")} shape={<OverviewShape />} />
    );
  return <OverviewView {...rest} projectName={projectName} summary={data} />;
}

export interface DecideScreenProps extends ScreenNavigation {
  port: ProjectScreensPort;
  /** The Overview row to open on (`suggested:<id>`, `conflict:<id>`). */
  defaultSelected?: string;
  keyboard?: boolean;
  /** Open with the list narrowed to the questions assigned to the reader. */
  assignedToMe?: boolean;
}

/** Decide for one project, read through the port. */
export function DecideScreen(props: DecideScreenProps) {
  return (
    <PortScope port={props.port}>
      <DecideContent {...props} />
    </PortScope>
  );
}

/**
 * The counts of the questions in `view`, read once the questions are on screen,
 * where the port reads them apart. The read ends with the screen that waits for
 * it, and when the questions are read again.
 */
function useDecideCounts(
  port: ProjectScreensPort,
  view: RulesDecideView | null,
  again: () => void,
): DecideCounts | undefined {
  const [read, setRead] = useState<{ of: unknown; counts: RulesDecideView | null }>({
    of: null,
    counts: null,
  });
  const wanted = !!port.decideCounts && !!view?.decisions.some((d) => d.uncounted);
  useEffect(() => {
    if (!wanted) return;
    const ended = new AbortController();
    const settle = (counts: RulesDecideView | null) => {
      if (!ended.signal.aborted) setRead({ of: view, counts });
    };
    port.decideCounts?.(ended.signal).then(settle, () => settle(null));
    return () => ended.abort();
  }, [port, view, wanted]);
  if (!wanted) return undefined;
  let status: DecideCounts["status"] = "reading";
  if (read.of === view) status = read.counts ? "read" : "failed";
  return { view: read.counts, status, again };
}

/**
 * What Decide reads and records through the port: the questions, the places
 * in their documents, the members a question can be assigned to, and what
 * keeping a typed form does.
 */
function useDecidePort(port: ProjectScreensPort) {
  const { data, error, reload } = usePortRead(port, "decide", () => port.decideView());
  const counts = useDecideCounts(port, data, reload);
  // A change to the project reads the questions again, and with them the place
  // on screen: PassageAt reads again when it is given another function. The
  // counts say nothing about the document, so they leave it where it is.
  const passage = useMemo<PassageRead>(() => (request) => port.passage(request), [port, data]);
  const decide = port.decide?.bind(port);
  const assign = port.assign?.bind(port);

  // The members a question can be assigned to, read once per port: null
  // while the read is in flight, and "failed" when it did not answer.
  const [members, setMembers] = useState<ScreenMember[] | null | "failed">(null);
  useEffect(() => {
    if (!port.assign || !port.members) {
      setMembers([]);
      return;
    }
    let current = true;
    setMembers(null);
    port.members().then(
      (list) => current && setMembers(list),
      () => current && setMembers("failed"),
    );
    return () => {
      current = false;
    };
  }, [port]);

  // What a keep does that its question does not state, read once the person
  // stops typing. Those of the questions of an earlier read are not drawn.
  const [asked, setAsked] = useState<KeepAsked | null>(null);
  const [consequences, setConsequences] = useState<{
    of: RulesDecideView | null;
    read: Record<string, RuleConsequence | "failed">;
  }>({ of: null, read: {} });
  const known = consequences.of === data ? consequences.read : {};
  const askedKey = asked && JSON.stringify(asked);
  const isKnown = !!askedKey && askedKey in known;
  useEffect(() => {
    if (!port.decideConsequence || !asked?.id || !askedKey || isKnown) return;
    const readConsequence = port.decideConsequence.bind(port);
    let current = true;
    const add = (kept: RuleConsequence | "failed") => {
      if (!current) return;
      setConsequences((c) => ({
        of: data,
        read: { ...(c.of === data ? c.read : {}), [askedKey]: kept },
      }));
    };
    const handle = window.setTimeout(() => {
      void readConsequence(asked).then(add, () => add("failed"));
    }, OTHER_DEBOUNCE_MS);
    return () => {
      current = false;
      window.clearTimeout(handle);
    };
  }, [asked, askedKey, isKnown, data, port]);

  return {
    data,
    error,
    counts,
    passage,
    nameOf: port.actorName?.bind(port),
    members,
    onAnswer:
      decide &&
      ((d: RuleDecision, answer: RuleAnswer, pick: DecidePick, forms?: FormAnswer) => {
        const { id, form, revision } = answerArgs(d, answer, pick);
        // Read again once the answer is recorded, so the counts follow it on
        // a port that reports no change, and once it is refused, because the
        // question can say something else by then.
        const record = forms
          ? decide(id, answer, form || undefined, revision, forms)
          : decide(id, answer, form || undefined, revision);
        return record.finally(reload);
      }),
    onAsk: setAsked,
    onAssign:
      assign &&
      ((d: RuleDecision, userId: string | null) => {
        const id = d.id ?? d.options[0]?.id ?? "";
        return assign(id, userId).finally(reload);
      }),
    keepConsequence: port.decideConsequence
      ? (of: KeepAsked): RuleConsequence | "failed" | undefined => known[JSON.stringify(of)]
      : undefined,
  };
}

function DecideContent({ port, assignedToMe, ...rest }: DecideScreenProps) {
  const { data, error, members, ...decide } = useDecidePort(port);
  return (
    <DecideView
      {...rest}
      {...decide}
      view={data}
      loading={!data && !error}
      error={error}
      members={Array.isArray(members) ? members : []}
      membersLoading={members === null}
      membersFailed={members === "failed"}
      defaultAssignedToMe={assignedToMe}
    />
  );
}

export interface QuestionScreenProps {
  port: ProjectScreensPort;
  /** The question: a suggestion's id, or one side's of a disagreement. */
  id: string;
  /** The answer was recorded, or the question was left for later. */
  onAnswered: (answer: RuleAnswer) => void;
  onOpenDocument?: (at: PassageAddress) => void;
  /** What is drawn when no such question waits. */
  gone: ReactNode;
  keyboard?: boolean;
}

/**
 * One question of a project, read through the port. The project's questions
 * are read once, so moving from one to the next draws it at once: keep the
 * screen mounted and change `id`.
 */
export function QuestionScreen(props: QuestionScreenProps) {
  return (
    <PortScope port={props.port}>
      <QuestionContent {...props} />
    </PortScope>
  );
}

function QuestionContent({
  port,
  id,
  onAnswered,
  onOpenDocument,
  gone,
  keyboard,
}: QuestionScreenProps) {
  const { data, error, members, onAnswer, ...decide } = useDecidePort(port);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<{ id: string; error: unknown } | null>(null);
  // The question whose answer stands beside a teammate's change that waits.
  const [suggested, setSuggested] = useState<string | null>(null);
  if (!data)
    return (
      <Pending error={error} title={t("The question could not be read")} shape={<DetailShape />} />
    );
  const d = decisionForRow(data.decisions, `suggested:${id}`);
  if (!d) return gone;
  return (
    <QuestionPane
      {...decide}
      key={decisionKey(d)}
      decision={d}
      members={Array.isArray(members) ? members : []}
      onOpenDocument={onOpenDocument}
      keyboard={keyboard}
      busy={busy}
      failure={failure?.id === id ? failure.error : undefined}
      suggested={suggested === id}
      onAnswer={
        onAnswer &&
        ((answer, pick, forms) => {
          // Later records nothing.
          if (answer === "later") return onAnswered(answer);
          setBusy(true);
          setFailure(null);
          setSuggested(null);
          onAnswer(d, answer, pick, forms)
            .then((result) => (result?.proposed_by?.length ? setSuggested(id) : onAnswered(answer)))
            .catch((err: unknown) => setFailure({ id, error: err }))
            .finally(() => setBusy(false));
        })
      }
    />
  );
}

export interface KeptRulesScreenProps {
  port: ProjectScreensPort;
}

/** Kept by, read through the port. A port with no keptRules draws nothing. */
export function KeptRulesScreen(props: KeptRulesScreenProps) {
  return (
    <PortScope port={props.port}>
      <KeptRulesContent {...props} />
    </PortScope>
  );
}

function KeptRulesContent({ port }: KeptRulesScreenProps) {
  const read = port.keptRules?.bind(port);
  const { data, error } = usePortRead(port, "decide", () => read?.() ?? Promise.resolve([]));
  if (!read) return null;
  return <KeptRulesView rules={data} error={error} nameOf={port.actorName?.bind(port)} />;
}
