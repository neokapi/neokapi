// The three screens read through a ProjectScreensPort: each reads what it
// draws from the port, reads again when the port reports a change, and offers
// the actions the port implements. A host with a data layer of its own can
// draw the views directly instead.

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ErrorNotice, LoadingSpinner } from "@neokapi/ui-primitives";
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
import { OverviewView, type OverviewViewProps } from "./OverviewView";
import { KeptRulesView } from "./KeptRulesView";
import { ReaderView } from "./ReaderView";
import type { ProjectScreensPort, ScreenNavigation } from "./port";
import type {
  RuleAnswer,
  RuleConsequence,
  RuleDecision,
  RulesDecideView,
  ScreenMember,
} from "./types";

/** How long a typed form rests before what keeping it does is read. */
const OTHER_DEBOUNCE_MS = 250;

/** Starts its children anew for another port. */
export function PortScope({ port, children }: { port: ProjectScreensPort; children: ReactNode }) {
  const [scope, setScope] = useState({ port, version: 0 });
  if (scope.port !== port) {
    setScope({ port, version: scope.version + 1 });
  }
  return <Fragment key={scope.version}>{children}</Fragment>;
}

/**
 * One read through the port: its answer, its error, and a way to read again.
 * It reads again when the port reports a change to what it reads, and when
 * `of` (what it reads, such as a path) changes.
 */
export function usePortRead<T>(
  port: ProjectScreensPort,
  what: "overview" | "reader" | "decide",
  read: () => Promise<T>,
  of = "",
) {
  const [answer, setAnswer] = useState<{ data: T; of: string } | null>(null);
  const sequence = useRef(0);
  const mounted = useRef(false);
  const [failed, setFailed] = useState<{ error: unknown; of: string } | null>(null);
  const readRef = useRef({ read, of });
  readRef.current = { read, of };
  const reload = useCallback(() => {
    if (!mounted.current) return;
    const request = ++sequence.current;
    const { read, of } = readRef.current;
    read().then(
      (data) => {
        if (request !== sequence.current) return;
        setAnswer({ data, of });
        setFailed(null);
      },
      (error: unknown) => {
        if (request === sequence.current) setFailed({ error, of });
      },
    );
  }, []);
  useEffect(() => {
    mounted.current = true;
    reload();
    const unsubscribe = port.subscribe?.((changed) => {
      if (changed === what) reload();
    });
    return () => {
      mounted.current = false;
      sequence.current++;
      unsubscribe?.();
    };
  }, [port, what, reload, of]);
  return {
    data: answer?.data ?? null,
    /** Whether `data` is an earlier answer, to another `of`. */
    earlier: !!answer && answer.of !== of,
    error: failed?.of === of ? failed.error : null,
    reload,
  };
}

/** What a screen draws while its first read is in flight, or when it fails. */
function Pending({ error, title }: { error: unknown; title: string }) {
  return (
    <div className="p-6">
      {error ? <ErrorNotice error={error} title={title} /> : <LoadingSpinner />}
    </div>
  );
}

export interface OverviewScreenProps
  extends
    ScreenNavigation,
    Pick<
      OverviewViewProps,
      "deeperLook" | "connectAI" | "suggestionsAction" | "setupPending" | "addFiles"
    > {
  port: ProjectScreensPort;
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
  const { data, error, reload } = usePortRead(port, "overview", () => port.overviewSummary());
  const [running, setRunning] = useState(false);
  const [runError, setRunError] = useState<unknown>(null);
  if (!data) return <Pending error={error} title={t("The project could not be read")} />;
  const runChecks = port.runChecks?.bind(port);
  return (
    <OverviewView
      {...rest}
      projectName={projectName}
      summary={data}
      running={running}
      runError={runError}
      onRun={
        runChecks &&
        (() => {
          setRunning(true);
          setRunError(null);
          runChecks()
            .catch((err: unknown) => setRunError(err))
            .finally(() => {
              setRunning(false);
              reload();
            });
        })
      }
    />
  );
}

export interface ReaderScreenProps extends ScreenNavigation {
  port: ProjectScreensPort;
  /** The file, project-relative. */
  path: string;
  focusBlockID?: string;
  onBack?: () => void;
  backLabel?: string;
}

/** The Reader on one file, read through the port. It draws no Fix. */
export function ReaderScreen(props: ReaderScreenProps) {
  return (
    <PortScope port={props.port}>
      <ReaderContent key={props.path} {...props} />
    </PortScope>
  );
}

function ReaderContent({ port, path, ...rest }: ReaderScreenProps) {
  const { data, error } = usePortRead(port, "reader", () => port.readerFile(path), path);
  if (!data) return <Pending error={error} title={t("The file could not be read")} />;
  return <ReaderView {...rest} reader={data} />;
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

  // What keeping a typed form does, read once the person stops typing.
  const [typed, setTyped] = useState<{ id: string; form: string } | null>(null);
  const [consequence, setConsequence] = useState<{
    id: string;
    form: string;
    kept: RuleConsequence | "failed";
  } | null>(null);
  useEffect(() => {
    if (!port.decideConsequence || !typed?.id || !typed.form) return;
    const readConsequence = port.decideConsequence.bind(port);
    let current = true;
    const handle = window.setTimeout(() => {
      void readConsequence(typed.id, typed.form).then(
        (kept) => {
          if (current) setConsequence({ ...typed, kept });
        },
        () => {
          if (current) setConsequence({ ...typed, kept: "failed" });
        },
      );
    }, OTHER_DEBOUNCE_MS);
    return () => {
      current = false;
      window.clearTimeout(handle);
    };
  }, [typed, port]);

  return {
    data,
    error,
    counts,
    passage,
    nameOf: port.actorName?.bind(port),
    members,
    onAnswer:
      decide &&
      ((d: RuleDecision, answer: RuleAnswer, pick: DecidePick) => {
        const { id, form, revision } = answerArgs(d, answer, pick);
        // Read again once the answer is recorded, so the counts follow it on
        // a port that reports no change, and once it is refused, because the
        // question can say something else by then.
        return decide(id, answer, form || undefined, revision).finally(reload);
      }),
    onOtherForm: (d: RuleDecision, form: string) => setTyped({ id: d.id ?? "", form: form.trim() }),
    onAssign:
      assign &&
      ((d: RuleDecision, userId: string | null) => {
        const id = d.id ?? d.options[0]?.id ?? "";
        return assign(id, userId).finally(reload);
      }),
    otherConsequence: port.decideConsequence
      ? (d: RuleDecision, form: string) =>
          consequence && consequence.id === d.id && consequence.form === form
            ? consequence.kept
            : undefined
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
  if (!data) return <Pending error={error} title={t("The question could not be read")} />;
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
        ((answer, pick) => {
          // Later records nothing.
          if (answer === "later") return onAnswered(answer);
          setBusy(true);
          setFailure(null);
          setSuggested(null);
          onAnswer(d, answer, pick)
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
