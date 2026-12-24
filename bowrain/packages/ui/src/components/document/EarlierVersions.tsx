import { EditionText, earlierWording, runsEdition } from "@neokapi/editor";
import { t } from "@neokapi/i18n-react/runtime";
import type { Run } from "@neokapi/kapi-format";
import { Button, LayerCard, When, decisionLabel, originLabel } from "@neokapi/ui-primitives";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { FileClock } from "lucide-react";
import { actorLabel } from "../../hooks/useMembersApi";
import type { BlockHistoryEntry } from "../../types/api";

/** A wording the translation had, and the last decision on it. */
export interface EarlierVersion {
  entry: BlockHistoryEntry;
  runs: readonly Run[];
  decision?: BlockHistoryEntry;
}

/** The entries that hold a wording. The rest say what became of one. */
const WORDINGS = new Set(["target_added", "target_modified"]);
/** The states a decision leaves a wording in. One that is taken back leaves none. */
const DECIDED = new Set(["approved", "rejected"]);

const contentOf = (runs: readonly Run[]) => runsEdition({ doc: "", block: "" }, "", runs);

/** The words, with each code where it stands. What the code says is no wording. */
const wordingOf = (runs: readonly Run[]) => {
  const { text, structures } = contentOf(runs);
  return JSON.stringify([text, structures]);
};

/**
 * The wordings a translation had before the one it has now, most recent first
 * and each once, from the history the server lists in that order.
 */
export function earlierVersions(
  history: readonly BlockHistoryEntry[],
  now: readonly Run[],
): EarlierVersion[] {
  const seen = new Set([wordingOf(now)]);
  const versions: EarlierVersion[] = [];
  // The last one on the wording, which can have taken back the ones before it.
  let decision: BlockHistoryEntry | undefined;
  for (const entry of history) {
    if (entry.changeType === "decision") decision ??= entry;
    if (!WORDINGS.has(entry.changeType)) continue;
    const runs = runsOf(entry);
    const wording = wordingOf(runs);
    const stood = decision && DECIDED.has(decision.origin);
    if (!seen.has(wording)) versions.push({ entry, runs, ...(stood && { decision }) });
    seen.add(wording);
    decision = undefined;
  }
  return versions;
}

/** The content of a version. An entry with no codes recorded holds its text alone. */
function runsOf({ codedText, text }: BlockHistoryEntry): readonly Run[] {
  return codedText ? (JSON.parse(codedText) as Run[]) : [{ text }];
}

/** Who wrote a version, or how it was made where nobody wrote it by hand. */
function writer({ author, authorName, origin }: BlockHistoryEntry): string {
  return (
    authorName ||
    (origin !== "human" && originLabel(origin)) ||
    actorLabel(author || undefined, undefined)
  );
}

export interface EarlierVersionsProps {
  at: PlaceText;
  versions: readonly EarlierVersion[];
  /** Writes the translation as a version has it. Absent for a reader who may not write it. */
  onRestore?: (runs: readonly Run[]) => void;
}

/** What a translation said before, with a way back to each wording. */
export function EarlierVersions({ at, versions, onRestore }: EarlierVersionsProps) {
  if (versions.length === 0) return null;
  const now = [...at.unit.source.runs, ...at.text.runs] as Run[];
  return (
    <LayerCard
      title={t("Earlier versions")}
      icon={<FileClock size={12} className="mt-0.5 shrink-0 text-muted-foreground" aria-hidden />}
      summary={versions.length}
      dataSlot="text-versions"
      defaultOpen={false}
    >
      <ul className="space-y-3">
        {versions.map(({ entry, runs, decision }) => {
          const { text, codes, structures } = contentOf(runs);
          return (
            <li key={entry.seq} className="space-y-1">
              <div className="rounded-md border bg-muted/30 px-2 py-1">
                <EditionText
                  text={text}
                  codes={codes}
                  structures={structures}
                  locale={at.locale}
                  className="text-xs"
                />
              </div>
              <div className="flex items-start gap-2">
                <div className="min-w-0 flex-1 text-[11px] text-muted-foreground">
                  <p>
                    <span translate="no">{writer(entry)}</span>
                    {" · "}
                    <When iso={entry.timestamp} />
                  </p>
                  {decision && (
                    <p>
                      {decisionLabel(decision.origin)}
                      {" · "}
                      <span translate="no">{writer(decision)}</span>
                    </p>
                  )}
                  {decision?.editReason && <p translate="no">{decision.editReason}</p>}
                </div>
                {onRestore && (
                  <Button
                    size="xs"
                    variant="outline"
                    onClick={() => onRestore(earlierWording(runs, now))}
                  >
                    {t("Restore")}
                  </Button>
                )}
              </div>
            </li>
          );
        })}
      </ul>
    </LayerCard>
  );
}
