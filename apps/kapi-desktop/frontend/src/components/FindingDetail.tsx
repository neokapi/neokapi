// One finding in the detail pane of the Checks page: what the check says, the
// actions on it, and the sentence it is about in its document.

import { type ReactNode, useMemo } from "react";
import { Compass, FileSearch, Loader2, Wand2 } from "lucide-react";
import {
  Badge,
  Button,
  FindingSnippet,
  findingOutcomeTone,
  findingToneBadgeClass,
  ListDetailPane,
  ListDetailToolbar,
} from "@neokapi/ui-primitives";
import { PassageAt, type PassageRead } from "@neokapi/ui-primitives/passage";
import type { PassageMarkKind } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { parsePlace } from "../lib/passages";
import type { DesktopFinding } from "../types/api";

/** What a check records about a text, which is what this page is about. */
const CHECK_MARKS: readonly PassageMarkKind[] = ["term", "finding", "voice"];

export interface FindingDetailProps {
  finding: DesktopFinding;
  read: PassageRead;
  /** Opens the document at the finding. */
  onOpenDocument: () => void;
  /** Opens the Context page at the point whose rules raised the finding. */
  onOpenContext?: () => void;
  /** Applies the finding's fix. Absent for a finding that has none. */
  onApplyFix?: () => void;
  /** A fix is on its way. */
  fixing?: boolean;
  /** What came of the fix, where it did not land: a text that changed, or a refusal. */
  outcome?: ReactNode;
}

export function FindingDetail({
  finding,
  read,
  onOpenDocument,
  onOpenContext,
  onApplyFix,
  fixing = false,
  outcome,
}: FindingDetailProps) {
  const at = useMemo(() => parsePlace(finding.place), [finding.place]);
  return (
    <ListDetailPane
      data-testid="finding-detail"
      toolbar={
        <ListDetailToolbar
          title={finding.message}
          actions={
            <>
              {/* The passage has this action beside the document's name. */}
              {!at && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={onOpenDocument}
                  data-testid="finding-open-document"
                >
                  <FileSearch aria-hidden />
                  {t("Open the document")}
                </Button>
              )}
              {onApplyFix && (
                <Button
                  size="sm"
                  disabled={fixing}
                  onClick={onApplyFix}
                  aria-keyshortcuts="f"
                  data-testid="finding-apply-fix"
                >
                  {fixing ? (
                    <Loader2 aria-hidden className="animate-spin" />
                  ) : (
                    <Wand2 aria-hidden />
                  )}
                  {t("Apply fix")}
                </Button>
              )}
            </>
          }
        />
      }
    >
      {finding.suggestion && <p className="text-sm">{finding.suggestion}</p>}
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
        <Badge
          variant="outline"
          className={findingToneBadgeClass(findingOutcomeTone(finding))}
          data-testid="finding-outcome"
        >
          {outcomeWord(finding)}
        </Badge>
        {(finding.rule || finding.category) && (
          <Badge
            variant="secondary"
            className="font-mono text-[10px] font-normal"
            translate="no"
            title={finding.rule}
            data-testid="finding-rule"
          >
            {ruleName(finding)}
          </Badge>
        )}
        {finding.lines && <Lines finding={finding} />}
        {onOpenContext && (
          <Button
            variant="link"
            size="xs"
            className="h-auto px-0 text-muted-foreground hover:text-foreground"
            onClick={onOpenContext}
            title={t("See the rules that apply here")}
            data-testid="finding-point"
          >
            <Compass aria-hidden />
            {finding.point ? (
              <span translate="no">{finding.point}</span>
            ) : (
              t("project default", "where a rule holds: everywhere in the project")
            )}
          </Button>
        )}
      </div>
      {outcome}
      {at ? (
        <PassageAt
          at={at}
          read={read}
          marks={CHECK_MARKS}
          textFirst
          rev={finding.rev}
          onOpenDocument={onOpenDocument}
          className="mt-1"
        />
      ) : (
        <Quoted finding={finding} />
      )}
    </ListDetailPane>
  );
}

/** What a finding does to the check, or that nobody has kept its rule yet. */
export function outcomeWord(finding: DesktopFinding): string {
  if (finding.suggested) return t("Suggested rule");
  return finding.fails
    ? t("Fails", "a finding that fails the check")
    : t("Reports", "a finding that does not fail the check");
}

/**
 * The rule that fired, by the name a person knows it by. A voice rule is known
 * by the pattern it matches, which its message puts in words, so its kind is
 * named instead.
 */
function ruleName(finding: DesktopFinding): string {
  return (finding.check !== "voice" && finding.rule) || finding.category;
}

/** A finding on a comment names the comment's block and the lines it spans in the file. */
function Lines({ finding }: { finding: DesktopFinding }) {
  if (!finding.lines) return null;
  const { first, last } = finding.lines;
  return (
    <span className="text-xs text-muted-foreground" data-testid="finding-location">
      {finding.block_id && (
        <span className="font-mono text-[11px]" translate="no">
          {finding.block_id}
          {" · "}
        </span>
      )}
      {first === last
        ? t("line {line}", { line: first })
        : t("lines {first}–{last}", { first, last })}
    </span>
  );
}

/**
 * The text of a finding that has no place in a document to show it in: the
 * comment it is on, or the words the check quoted.
 */
function Quoted({ finding }: { finding: DesktopFinding }) {
  const onSource = finding.field !== "target";
  const runs = onSource ? finding.source_runs : finding.target_runs;
  if (!finding.original_text && !runs?.length) return null;
  return (
    <div className="border-l-2 border-border pl-3 text-sm" data-testid="finding-quote">
      <FindingSnippet
        runs={runs}
        anchor={onSource ? finding.position : undefined}
        locale={finding.locale}
        tone={findingOutcomeTone(finding)}
        label={finding.message}
        fallbackText={finding.original_text}
      />
    </div>
  );
}
