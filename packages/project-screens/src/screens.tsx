// The three screens read through a ProjectScreensPort: each reads what it
// draws from the port, reads again when the port reports a change, and offers
// the actions the port implements. A host with a data layer of its own can
// draw the views directly instead.

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ErrorNotice, LoadingSpinner } from "@neokapi/ui-primitives";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { DecideView, answerArgs } from "./DecideView";
import { OverviewView, type OverviewViewProps } from "./OverviewView";
import { KeptRulesView } from "./KeptRulesView";
import { ReaderView } from "./ReaderView";
import type { ProjectScreensPort, ScreenNavigation } from "./port";
import type {
  ReaderFile,
  ReaderFixFiled,
  ReaderProposal,
  ReaderRefusal,
  RuleConsequence,
  ScreenMember,
} from "./types";

/** How long a typed form rests before what keeping it does is read. */
const OTHER_DEBOUNCE_MS = 250;

function PortScope({ port, children }: { port: ProjectScreensPort; children: ReactNode }) {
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
function usePortRead<T>(
  port: ProjectScreensPort,
  what: "overview" | "reader" | "decide",
  read: () => Promise<T>,
  of = "",
) {
  const [data, storeData] = useState<T | null>(null);
  const sequence = useRef(0);
  const mounted = useRef(false);
  const setData = (next: T) => {
    sequence.current++;
    storeData(next);
    setError(null);
  };
  const [error, setError] = useState<unknown>(null);
  const readRef = useRef(read);
  readRef.current = read;
  const reload = useCallback(() => {
    if (!mounted.current) return;
    const request = ++sequence.current;
    readRef.current().then(
      (next) => {
        if (request !== sequence.current) return;
        storeData(next);
        setError(null);
      },
      (err: unknown) => {
        if (request === sequence.current) setError(err);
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
  return { data, setData, error, reload };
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
  /** Open a proposal a fix filed. Absent, its id is drawn with no link. */
  onOpenProposal?: (id: string) => void;
}

/** Whether a fix answered with what it filed rather than the file read again. */
function filed(answer: ReaderFile | ReaderFixFiled): answer is ReaderFixFiled {
  return "proposed" in answer;
}

/** The Reader on one file, read through the port. */
export function ReaderScreen(props: ReaderScreenProps) {
  return (
    <PortScope port={props.port}>
      <ReaderContent key={props.path} {...props} />
    </PortScope>
  );
}

function ReaderContent({ port, path, ...rest }: ReaderScreenProps) {
  const { data, setData, error } = usePortRead(port, "reader", () => port.readerFile(path), path);
  // A fix answers with the file read again, or with the proposals it filed.
  // Its refusals are kept apart from the read: a later read carries no
  // refusal of its own. The proposals filed on this page stay drawn, since
  // the file does not change until a person approves one.
  const [refused, setRefused] = useState<ReaderRefusal[] | null>(null);
  const [proposed, setProposed] = useState<ReaderProposal[]>([]);
  const [fixing, setFixing] = useState<{ id?: string; all?: boolean } | null>(null);
  const [fixError, setFixError] = useState<unknown>(null);
  if (!data) return <Pending error={error} title={t("The file could not be read")} />;
  const fix = (
    run: () => Promise<ReaderFile | ReaderFixFiled>,
    at: { id?: string; all?: boolean },
  ) => {
    setFixing(at);
    setFixError(null);
    run()
      .then((next) => {
        if (filed(next)) {
          setRefused(next.refused);
          setProposed((before) => {
            const ids = new Set(next.proposed.map((p) => p.finding_id));
            return [...before.filter((p) => !ids.has(p.finding_id)), ...next.proposed];
          });
          return;
        }
        setData(next);
        setRefused(next.refused);
      })
      .catch((err: unknown) => setFixError(err))
      .finally(() => setFixing(null));
  };
  const fixFinding = port.fixFinding?.bind(port);
  const fixFile = port.fixFile?.bind(port);
  return (
    <ReaderView
      {...rest}
      reader={data}
      refused={refused ?? data.refused}
      proposed={proposed}
      busy={fixing !== null}
      fixingID={fixing?.id}
      fixingAll={!!fixing?.all}
      fixError={fixError}
      onFix={fixFinding && ((id) => fix(() => fixFinding(path, id), { id }))}
      onFixAll={fixFile && (() => fix(() => fixFile(path), { all: true }))}
    />
  );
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

function DecideContent({ port, assignedToMe, ...rest }: DecideScreenProps) {
  const { data, error, reload } = usePortRead(port, "decide", () => port.decideView());
  // A change to the project reads the questions again, and with them the place
  // on screen: PassageAt reads again when it is given another function.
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
    kept: RuleConsequence;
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
          if (current) setConsequence(null);
        },
      );
    }, OTHER_DEBOUNCE_MS);
    return () => {
      current = false;
      window.clearTimeout(handle);
    };
  }, [typed, port]);

  return (
    <DecideView
      {...rest}
      view={data}
      passage={passage}
      loading={!data && !error}
      error={error}
      nameOf={port.actorName?.bind(port)}
      onAnswer={
        decide &&
        ((d, answer, pick) => {
          const { id, form, revision } = answerArgs(d, answer, pick);
          // Read again once the answer is recorded, so the counts follow it on
          // a port that reports no change.
          return decide(id, answer, form || undefined, revision).finally(reload);
        })
      }
      onOtherForm={(d, form) => setTyped({ id: d.id ?? "", form: form.trim() })}
      members={Array.isArray(members) ? members : []}
      membersLoading={members === null}
      membersFailed={members === "failed"}
      defaultAssignedToMe={assignedToMe}
      onAssign={
        assign &&
        ((d, userId) => {
          const id = d.id ?? d.options[0]?.id ?? "";
          return assign(id, userId).finally(reload);
        })
      }
      otherConsequence={(d, form) =>
        consequence && consequence.id === d.id && consequence.form === form
          ? consequence.kept
          : undefined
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
