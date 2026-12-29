// What the page of a document reads and writes in Kapi Desktop: its text a
// passage at a time, what the checks and the context say of the file, and the
// change sets that write it. A person at the keyboard may do all of it, where
// the document's format takes edits.

import { useCallback, useMemo, useRef } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import type { ReplaceTextOp } from "@neokapi/contract-types";
import { contentChangeSet, readOutcome, type ChangePort } from "@neokapi/editor";
import type { DocumentTextPort, FixAll, ProjectScreensPort } from "@neokapi/project-screens";
import type { FixOutcome, PassageFixes, PassageRead } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";

import { api } from "../hooks/useApi";
import { useWailsEvents } from "../hooks/useWailsEvent";
import type { ReaderFile, ReaderFinding } from "../types/api";
import { tabChanges } from "./changes";
import { CONTENT_EVENTS, FRESH_MS, usePassages } from "./passages";
import { localPreviewPort } from "./previewPort";
import { qk } from "./queryKeys";

export interface DocumentAccess {
  passages: PassageRead;
  text: DocumentTextPort;
  /** The fixes a person can send. Absent where the format takes no edits. */
  fixes?: PassageFixes;
  fixAll?: FixAll;
  /** What the panel beside the document reads through. */
  checks: ProjectScreensPort;
  changes: ChangePort;
}

/**
 * What the checks find in a file, in its original and in every translation. The
 * backend counts the findings in the project's last run too, so the counts of
 * the other pages are read again with them.
 */
export function readerFileQuery(qc: QueryClient, tabID: string, doc: string) {
  return {
    queryKey: [...qk.readerFile(tabID, doc), "findings"],
    // Whatever changes a finding says so, and the read is then out of date.
    staleTime: FRESH_MS,
    queryFn: async () => {
      const file = await api.readerFile(tabID, doc);
      void qc.invalidateQueries({ queryKey: qk.overviewSummary(tabID) });
      if (!file) throw new Error(t("The file could not be read"));
      return file;
    },
  };
}

/**
 * The rules in a file for text in `language`. Checking the file takes many times
 * as long as reading them, and its findings are the same in every language.
 */
function readerRulesQuery(tabID: string, doc: string, language: string) {
  return {
    queryKey: [...qk.readerFile(tabID, doc), "rules", language],
    staleTime: FRESH_MS,
    queryFn: async () => {
      const rules = await api.readerRules(tabID, doc, language);
      if (!rules) throw new Error(t("The file could not be read"));
      return rules;
    },
  };
}

/**
 * A file as its original has it: without the findings about its translations,
 * which are read in the language they are about.
 */
export function originalOf(file: ReaderFile): ReaderFile {
  const mine = (f: ReaderFinding) => !f.locale;
  const document = file.document.filter(mine);
  const blocks = file.blocks.map((b) => ({ ...b, findings: b.findings.filter(mine) }));
  const kept = [...document, ...blocks.flatMap((b) => b.findings)];
  return {
    ...file,
    document,
    blocks,
    findings: kept.length,
    fixable: kept.filter((f) => f.fixable).length,
  };
}

/** The page of `doc`. `languages` is how many languages it is translated into. */
export function useDocumentAccess(tabID: string, doc: string, languages: number): DocumentAccess {
  const qc = useQueryClient();
  const { read, readAgain } = usePassages(tabID);
  const changes = useMemo(() => tabChanges(tabID), [tabID]);
  const listeners = useRef(new Set<() => void>());

  const checkAgain = useCallback(() => {
    void qc.invalidateQueries({ queryKey: qk.readerFile(tabID, doc) });
    void qc.invalidateQueries({ queryKey: qk.reviewUnits(tabID) });
    for (const changed of listeners.current) changed();
  }, [qc, tabID, doc]);
  useWailsEvents(CONTENT_EVENTS, checkAgain);

  // Also a refusal can mean that the text on screen is an old one. The findings
  // are read with nothing on screen that shows them too, for the counts of the
  // other pages.
  const changed = useCallback(() => {
    readAgain();
    checkAgain();
    const findings = readerFileQuery(qc, tabID, doc);
    if (qc.isFetching({ queryKey: findings.queryKey }) === 0) void qc.prefetchQuery(findings);
  }, [readAgain, checkAgain, qc, tabID, doc]);

  const { data: format } = useQuery({
    queryKey: qk.documentFormat(tabID, doc),
    queryFn: () => changes.describe({ doc }),
  });
  const written = !!format?.ops.set_content;

  // The same from one read of the text to the next: the panel says what became of
  // a fix, and starts anew with another port.
  const access = useMemo<Omit<DocumentAccess, "passages">>(() => {
    const apply: ChangePort["apply"] = (set) => changes.apply(set).finally(changed);
    // Findings that nothing has changed since are shown at once. When they are
    // old they are read again meanwhile, and the panel is told of a difference.
    const findings = async (path: string): Promise<ReaderFile> => {
      const query = readerFileQuery(qc, tabID, path);
      const before = qc.getQueryState<ReaderFile>(query.queryKey);
      const now = qc.fetchQuery(query);
      if (!before?.data || before.isInvalidated) return now;
      now.then(
        (file) => {
          if (file !== before.data) for (const changed of listeners.current) changed();
        },
        () => {},
      );
      return before.data;
    };
    const send = async (fixes: ReplaceTextOp[], note: string): Promise<FixOutcome> => {
      const result = await apply(contentChangeSet(fixes, { note }));
      return result
        ? fixOutcome(result)
        : { status: "refused", reason: t("The change returned no result") };
    };
    return {
      changes,
      text: {
        languages: languages || undefined,
        apply,
        rights: ({ ref }) =>
          !written ? {} : ref.edition ? { edit: "write", decide: true } : { edit: "write" },
      },
      ...(written && {
        fixes: {
          how: () => "write",
          send: (marks) =>
            send(
              marks.flatMap((m) => (m.fix ? [m.fix] : [])),
              [...new Set(marks.map((m) => m.title))].join("; "),
            ),
        },
        // The backend sets a fix aside that would break another rule, and
        // writes the rest.
        fixAll: {
          how: "write",
          send: async () => allFixed(await api.fixFile(tabID, doc).finally(changed)),
        },
      }),
      checks: {
        ...localPreviewPort(tabID),
        readerFile: async (path, language) => {
          const [file, rules] = await Promise.all([
            findings(path),
            language ? qc.fetchQuery(readerRulesQuery(tabID, path, language)) : undefined,
          ]);
          return { ...originalOf(file), ...rules };
        },
        subscribe: (onChange) => {
          const reread = () => onChange("reader");
          listeners.current.add(reread);
          return () => void listeners.current.delete(reread);
        },
      },
    };
  }, [changes, changed, written, languages, qc, tabID, doc]);
  return { passages: read, ...access };
}

/** What became of the fixes a change set held. */
function fixOutcome(result: NonNullable<Awaited<ReturnType<ChangePort["apply"]>>>): FixOutcome {
  const outcome = readOutcome(result);
  if (outcome.status === "applied") {
    const outdated = result.ops.flatMap((op) =>
      (op.invalidates ?? []).map((i) => `${op.at?.block} ${i.edition}`),
    );
    return { status: "written", outdated: new Set(outdated).size };
  }
  if (outcome.status === "stale") {
    return {
      status: "refused",
      reason: t("This block has changed since it was checked. You now see it as it is."),
    };
  }
  if (outcome.status === "gate_failed") {
    return {
      status: "refused",
      reason: t("The new words would break another rule. {findings}", {
        findings: outcome.findings.map((f) => f.message).join(" "),
      }),
    };
  }
  return { status: "refused", reason: outcome.error.message };
}

/** What became of every fix of a file, some of which can have been set aside. */
function allFixed(file: ReaderFile | null): FixOutcome {
  if (!file || file.refused.length === 0) return { status: "written" };
  return {
    status: "refused",
    reason: t(
      "{count, plural, one {# fix was not made.} other {# fixes were not made.}} {reason}",
      {
        count: file.refused.length,
        reason: [...new Set(file.refused.map((r) => r.reason))].join(" "),
      },
    ),
  };
}
