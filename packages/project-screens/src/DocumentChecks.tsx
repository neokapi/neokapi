// What holds for a document as a whole, for the page that shows it: what the
// checks found in it, each leading to its text, and the rules at its place.

import { useState } from "react";
import type { ReplaceTextOp } from "@neokapi/contract-types";
import {
  Button,
  ErrorNotice,
  LoadingSpinner,
  LocaleLabel,
  SectionHeading,
  findingOutcomeTone,
  findingToneTextClass,
} from "@neokapi/ui-primitives";
import { FixSaid, type FixOutcome } from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { Wand2 } from "lucide-react";
import type { ProjectScreensPort, ScreenNavigation } from "./port";
import { KindMark, RulesHere } from "./RulesHere";
import { PortScope, usePortRead } from "./screens";
import type { ReaderFile, ReaderFinding } from "./types";
import { DocumentChecksShape } from "./shapes";

/** The findings listed before the reader asks for all of them. */
const FINDINGS_SHOWN = 6;

/** Sends every fix of a document in one go. */
export interface FixAll {
  /** Whether they are written, or proposed to somebody who may write them. */
  how: "write" | "propose";
  send: (fixes: ReplaceTextOp[]) => Promise<FixOutcome>;
}

export interface DocumentChecksProps extends ScreenNavigation {
  port: ProjectScreensPort;
  /** The document. */
  path: string;
  /** The language of the translation the page shows. The findings are of the original. */
  translation?: string;
  /** The text the page is at, by its key or its id. */
  place?: string;
  /** Goes to a text of the document, by its key. */
  onPlace: (block: string) => void;
  /** Absent for a reader who may not change the document. */
  fixAll?: FixAll;
}

/** The findings of a document and the rules at its place, read through the port. */
export function DocumentChecks(props: DocumentChecksProps) {
  return (
    <PortScope port={props.port}>
      <Checks key={props.path} {...props} />
    </PortScope>
  );
}

function Checks({ port, path, translation, place, onPlace, fixAll, ...nav }: DocumentChecksProps) {
  const { data, earlier, error } = usePortRead(
    port,
    "reader",
    () => port.readerFile(path, translation),
    [path, translation].join("\n"),
  );
  const unread = error ? (
    <ErrorNotice error={error} title={t("The rules could not be read")} />
  ) : (
    <DocumentChecksShape />
  );
  if (!data) return unread;
  return (
    <div className="space-y-6">
      <Findings
        file={data}
        translated={!!translation}
        place={place}
        onPlace={onPlace}
        fixAll={fixAll}
      />
      {/* The findings of the original hold in every language, and the rules in their own. */}
      <RulesHere reader={data} nav={nav} pending={earlier && unread} />
    </div>
  );
}

/** What a check says, and each place in the document it says it about. */
interface Found {
  finding: ReaderFinding;
  /** The texts in reading order, none for a finding about the whole document. */
  at: { index: number; block: string }[];
}

/** The findings of a document, the same one in several texts as one. */
function foundIn(file: ReaderFile): Found[] {
  const said = new Map<string, Found>();
  const add = (finding: ReaderFinding, at?: Found["at"][number]) => {
    const { kind, fails, suggested, locale, label } = finding;
    const key = [kind, fails, suggested, locale, label].join("\n");
    const was = said.get(key) ?? { finding, at: [] };
    if (at) was.at.push(at);
    said.set(key, was);
  };
  for (const finding of file.document) add(finding);
  file.blocks.forEach((b, index) => {
    for (const finding of b.findings) add(finding, { index, block: b.key ?? b.id });
  });
  return [...said.values()];
}

function Findings({
  file,
  translated,
  place,
  onPlace,
  fixAll,
}: { file: ReaderFile; translated: boolean } & Pick<
  DocumentChecksProps,
  "place" | "onPlace" | "fixAll"
>) {
  const [all, setAll] = useState(false);
  const found = foundIn(file);
  const shown = all ? found : found.slice(0, FINDINGS_SHOWN);
  const here = place ? file.blocks.findIndex((b) => b.key === place || b.id === place) : -1;
  const fixes = file.blocks.flatMap((b) => b.findings.flatMap((f) => (f.fix ? [f.fix] : [])));
  return (
    <section data-slot="document-findings" className="space-y-2">
      <SectionHeading count={file.findings || undefined}>
        {translated ? t("Findings in the original") : t("Findings")}
      </SectionHeading>
      {found.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          {file.verdict === "did_not_run"
            ? t("Nothing is checked here, because no voice and no terms are set for this document.")
            : t("The checks found nothing.")}
        </p>
      ) : (
        <ul role="list">
          {shown.map((f) => (
            <li key={f.finding.id}>
              <Finding found={f} here={here} onPlace={onPlace} />
            </li>
          ))}
        </ul>
      )}
      {shown.length < found.length && (
        <Button size="xs" variant="ghost" onClick={() => setAll(true)}>
          {t("Show {count} more", "a button: list the other findings", {
            count: found.length - shown.length,
          })}
        </Button>
      )}
      {fixAll && <FixEvery fixes={fixes} fixAll={fixAll} />}
    </section>
  );
}

/**
 * One finding, which leads to its text. One in several texts leads to the next
 * of them after the place the page is at, and says which one that is.
 */
function Finding({
  found: { finding, at },
  here,
  onPlace,
}: {
  found: Found;
  here: number;
  onPlace: (block: string) => void;
}) {
  const now = at.findIndex((a) => a.index === here);
  const next = at.find((a) => a.index > here) ?? at[0];
  const line = (
    <>
      <KindMark kind={finding.kind} short />
      {/* The check's own wording, never a string to translate. */}
      <span
        translate="no"
        className={`min-w-0 text-sm ${findingToneTextClass(findingOutcomeTone(finding))}`}
      >
        {finding.label}
      </span>
      {/* A host whose page shows the translations lists theirs apart. */}
      {finding.locale && (
        <LocaleLabel
          locale={finding.locale}
          hideCode
          className="shrink-0 pt-0.5 text-xs text-muted-foreground"
        />
      )}
      {at.length > 1 && (
        <span className="ms-auto shrink-0 pt-0.5 text-xs text-muted-foreground tabular-nums">
          {now < 0
            ? t("{count, plural, one {# place} other {# places}}", "where a finding is", {
                count: at.length,
              })
            : t("{number} of {count}", "which place of a finding the page is at", {
                number: now + 1,
                count: at.length,
              })}
        </span>
      )}
    </>
  );
  const row = "flex w-full items-start gap-2 rounded-md py-1.5 text-left";
  if (!next) return <div className={row}>{line}</div>;
  return (
    <button
      type="button"
      className={`${row} -mx-2 px-2 hover:bg-accent focus-visible:bg-accent`}
      onClick={() => onPlace(next.block)}
    >
      {line}
    </button>
  );
}

/** One action for the fixes of the whole document, where there are several. */
function FixEvery({ fixes, fixAll }: { fixes: ReplaceTextOp[]; fixAll: FixAll }) {
  const [sent, setSent] = useState<"" | "sending" | FixOutcome>("");
  const outcome = typeof sent === "object" ? sent : undefined;
  const send = async () => {
    setSent("sending");
    setSent(
      await fixAll.send(fixes).catch((error: unknown) => ({
        status: "refused" as const,
        reason: error instanceof Error ? error.message : String(error),
      })),
    );
  };
  // Fixes that wait for approval are still in the document.
  const offered = fixes.length > 1 && outcome?.status !== "proposed";
  return (
    <div className="space-y-1">
      {offered && (
        <Button
          size="xs"
          variant="outline"
          disabled={sent === "sending"}
          onClick={() => void send()}
        >
          {sent === "sending" ? <LoadingSpinner size="sm" /> : <Wand2 aria-hidden />}
          {fixAll.how === "write"
            ? t("Fix all {count}", "a button: write every fix of a document", {
                count: fixes.length,
              })
            : t("Suggest all {count} changes", "a button: propose every fix of a document", {
                count: fixes.length,
              })}
        </Button>
      )}
      <div
        role="status"
        className={`flex items-center gap-1.5 text-xs [&>svg]:size-3.5 [&>svg]:shrink-0 ${
          outcome?.status === "refused" ? "text-warning-ink" : "text-muted-foreground"
        }`}
      >
        {outcome && <FixSaid outcome={outcome} />}
      </div>
    </div>
  );
}
