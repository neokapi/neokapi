// What the checks found in the translations of a document: on a translation,
// each finding and the texts it is about; on the original, how many there are in
// each language. The findings of the original are the shared panel's.

import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { PassageAddress } from "@neokapi/contract-types";
import {
  Button,
  LocaleLabel,
  SectionHeading,
  findingOutcomeTone,
  findingToneTextClass,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { readerFileQuery } from "../../lib/document";

/** The rows listed before the person asks for all of them. */
const SHOWN = 6;

export interface TranslationFindingsProps {
  tabID: string;
  doc: string;
  /** The language on the page. Absent on the original. */
  language?: string;
  /** The text the page is at, by its key or its id. */
  place?: string;
  onPlace: (at: PassageAddress) => void;
}

interface Row {
  key: string;
  label: ReactNode;
  count: number;
  /** The texts it is found in, in reading order. */
  at: { index: number; to: PassageAddress }[];
}

export function TranslationFindings({
  tabID,
  doc,
  language,
  place,
  onPlace,
}: TranslationFindingsProps) {
  const qc = useQueryClient();
  const { data } = useQuery(readerFileQuery(qc, tabID, doc, language));
  const [all, setAll] = useState(false);

  const rows = new Map<string, Row>();
  data?.blocks.forEach((b, index) => {
    for (const f of b.findings) {
      if (!f.locale || (language && f.locale !== language)) continue;
      const key = language ? [f.kind, f.fails, f.suggested, f.label].join("\n") : f.locale;
      const row: Row = rows.get(key) ?? {
        key,
        // A check's own wording is never a string to translate.
        label: language ? (
          <span translate="no" className={findingToneTextClass(findingOutcomeTone(f))}>
            {f.label}
          </span>
        ) : (
          <LocaleLabel locale={f.locale} hideCode />
        ),
        count: 0,
        at: [],
      };
      row.count += 1;
      if (row.at[row.at.length - 1]?.index !== index) {
        row.at.push({ index, to: { doc, block: b.key ?? b.id, edition: f.locale } });
      }
      rows.set(key, row);
    }
  });
  const found = [...rows.values()];
  if (found.length === 0) return null;
  const shown = all ? found : found.slice(0, SHOWN);
  const here = data!.blocks.findIndex((b) => (b.key ?? b.id) === place);
  return (
    <section data-slot="translation-findings" className="mb-6 space-y-2">
      <SectionHeading count={found.reduce((n, row) => n + row.count, 0)}>
        {language ? t("Findings in this translation") : t("Findings in the translations")}
      </SectionHeading>
      <ul role="list">
        {shown.map(({ key, label, count, at }) => (
          <li key={key}>
            <button
              type="button"
              className="-mx-2 flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-accent focus-visible:bg-accent"
              onClick={() => onPlace((at.find((a) => a.index > here) ?? at[0]!).to)}
            >
              <span className="min-w-0">{label}</span>
              {(at.length > 1 || !language) && (
                <span className="ms-auto shrink-0 pt-0.5 text-xs tabular-nums text-muted-foreground">
                  {language
                    ? t("{count, plural, one {# place} other {# places}}", "where a finding is", {
                        count: at.length,
                      })
                    : count}
                </span>
              )}
            </button>
          </li>
        ))}
      </ul>
      {shown.length < found.length && (
        <Button size="xs" variant="ghost" onClick={() => setAll(true)}>
          {t("Show {count} more", "a button: list the other findings", {
            count: found.length - shown.length,
          })}
        </Button>
      )}
    </section>
  );
}
