// The impact preview (Apache-2.0): a proposed governance change, and what it
// would do before anyone makes it. The counts lead: blocks governed
// differently, blocks over a limit, approvals going stale and the cost of a
// re-draft. A table lists each collection and language it reaches. Nothing
// here writes; applying the change is a person's decision, made elsewhere.

import { useState } from "react";
import type { ReactNode } from "react";
import {
  Button,
  Input,
  Label,
  SimpleTooltip,
  StatRow,
  ToggleGroup,
  ToggleGroupItem,
} from "@neokapi/ui-primitives";
import type { StatItem } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { ImpactAnswer, ImpactChange } from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";

export interface ImpactPreviewProps {
  source: ContextDataSource;
  /** The change to start from, such as a term rule for the term a page shows. */
  initial?: Partial<{ term: string; replacement: string; locale: string }>;
  /** Apply the previewed change. Absent, Apply is drawn disabled. */
  onApply?: (change: ImpactChange) => void;
  /** Why Apply is disabled, as its tooltip, when the surface cannot apply. */
  applyNote?: string;
  className?: string;
}

type Kind = "term_rule" | "voice" | "move";

/** The change the form describes, or undefined while a required field is empty. */
function changeOf(kind: Kind, f: Record<string, string>): ImpactChange | undefined {
  switch (kind) {
    case "term_rule":
      if (!f.term || !f.replacement) return undefined;
      return {
        kind,
        term: f.term,
        replacement: f.replacement,
        locale: f.locale || undefined,
        scope: f.scope || undefined,
      };
    case "voice":
      if (!f.profile || !f.voice) return undefined;
      return { kind, profile: f.profile, voice: f.voice };
    case "move":
      if (!f.collection || !f.to) return undefined;
      return { kind, collection: f.collection, to: f.to };
  }
}

function Field({
  id,
  label,
  value,
  onChange,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (v: string) => void;
}) {
  return (
    <div className="flex min-w-40 flex-1 flex-col gap-1">
      <Label htmlFor={id} className="text-[11px] text-muted-foreground">
        {label}
      </Label>
      <Input id={id} value={value} onChange={(e) => onChange(e.target.value)} />
    </div>
  );
}

/** An estimate with two significant digits. More digits suggest a precise count. */
function about(tokens: number): number {
  return Number(tokens.toPrecision(2));
}

function Result({ answer, onlyChanged }: { answer: ImpactAnswer; onlyChanged: boolean }) {
  const changed = answer.scopes.filter((s) => s.changed);
  const governedDifferently = changed.reduce((n, s) => n + s.blocks, 0);
  const overLimit = answer.unavailable.find((u) => u.startsWith("over_limit"));
  const stats: StatItem[] = [
    { id: "governed", value: governedDifferently, label: t("blocks governed differently") },
    {
      id: "stale",
      value: answer.totals.would_stale,
      label: t("approvals going stale"),
      tone: answer.totals.would_stale > 0 ? "warning" : "default",
    },
    { id: "tokens", value: about(answer.totals.token_estimate), label: t("tokens to re-draft") },
  ];
  const rows = answer.scopes
    .filter((s) => !onlyChanged || s.changed)
    .flatMap((s) =>
      (s.locales.length ? s.locales : [undefined]).map((l) => ({ scope: s, locale: l })),
    )
    .filter((r) => !onlyChanged || !r.locale || r.locale.changed);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start gap-x-7 gap-y-3">
        <StatRow items={stats} />
        <div
          className="flex flex-col items-start"
          title={overLimit}
          data-testid="impact-over-limit"
        >
          <span className="text-2xl font-semibold text-muted-foreground">–</span>
          <span className="text-[11px] text-muted-foreground">
            {overLimit ? t("over a limit (not measured here)") : t("over a limit")}
          </span>
        </div>
      </div>
      <div className="overflow-x-auto rounded-xl border bg-card">
        <table className="w-full text-sm" data-testid="impact-table">
          <thead>
            <tr className="text-left text-[11px] text-muted-foreground">
              <th className="px-3 py-2 font-medium">{t("Collection")}</th>
              <th className="px-3 py-2 font-medium">{t("Language")}</th>
              <th className="px-3 py-2 text-right font-medium">{t("Blocks")}</th>
              <th className="px-3 py-2 text-right font-medium">{t("Approvals")}</th>
              <th className="px-3 py-2 text-right font-medium">{t("Going stale")}</th>
              <th className="px-3 py-2 text-right font-medium">{t("Tokens")}</th>
            </tr>
          </thead>
          <tbody className="tabular-nums">
            {rows.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-3 py-4 text-center text-xs text-muted-foreground">
                  {t("The change reaches no block.")}
                </td>
              </tr>
            ) : (
              rows.map(({ scope, locale }) => (
                <tr
                  key={`${scope.collection}:${locale?.locale ?? ""}`}
                  className="border-t"
                  data-changed={locale ? locale.changed : scope.changed}
                >
                  <td className="px-3 py-2" translate="no">
                    {scope.collection}
                  </td>
                  <td className="px-3 py-2 font-mono text-xs" translate="no">
                    {locale?.locale ?? "–"}
                  </td>
                  <td className="px-3 py-2 text-right">{scope.blocks}</td>
                  <td className="px-3 py-2 text-right">{locale?.current ?? "–"}</td>
                  <td className="px-3 py-2 text-right">
                    {locale ? (
                      <span className={locale.would_stale > 0 ? "text-warning-ink" : undefined}>
                        {locale.would_stale}
                      </span>
                    ) : (
                      "–"
                    )}
                  </td>
                  <td className="px-3 py-2 text-right">
                    {locale ? about(locale.token_estimate) : "–"}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function ImpactPreview({
  source,
  initial,
  onApply,
  applyNote,
  className,
}: ImpactPreviewProps) {
  const [kind, setKind] = useState<Kind>("term_rule");
  const [fields, setFields] = useState<Record<string, string>>({
    term: initial?.term ?? "",
    replacement: initial?.replacement ?? "",
    locale: initial?.locale ?? "",
  });
  const [editing, setEditing] = useState(true);
  const [onlyChanged, setOnlyChanged] = useState(true);
  const [answer, setAnswer] = useState<ImpactAnswer | undefined>(undefined);
  const [error, setError] = useState<Error | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const set = (k: string) => (v: string) => setFields((f) => ({ ...f, [k]: v }));
  const change = changeOf(kind, fields);

  const preview = async () => {
    if (!change || !source.impact) return;
    setBusy(true);
    setError(undefined);
    try {
      setAnswer(await source.impact(change));
      setEditing(false);
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setBusy(false);
    }
  };

  if (!source.impact) return null;

  let form: ReactNode;
  switch (kind) {
    case "term_rule":
      form = (
        <>
          <Field
            id="impact-term"
            label={t("Term")}
            value={fields.term ?? ""}
            onChange={set("term")}
          />
          <Field
            id="impact-replacement"
            label={t("Use instead")}
            value={fields.replacement ?? ""}
            onChange={set("replacement")}
          />
          <Field
            id="impact-locale"
            label={t("Language (optional)")}
            value={fields.locale ?? ""}
            onChange={set("locale")}
          />
        </>
      );
      break;
    case "voice":
      form = (
        <>
          <Field
            id="impact-profile"
            label={t("Place")}
            value={fields.profile ?? ""}
            onChange={set("profile")}
          />
          <Field
            id="impact-voice"
            label={t("Voice profile")}
            value={fields.voice ?? ""}
            onChange={set("voice")}
          />
        </>
      );
      break;
    case "move":
      form = (
        <>
          <Field
            id="impact-collection"
            label={t("Collection")}
            value={fields.collection ?? ""}
            onChange={set("collection")}
          />
          <Field
            id="impact-to"
            label={t("To place")}
            value={fields.to ?? ""}
            onChange={set("to")}
          />
        </>
      );
      break;
  }

  const apply = (
    <Button
      size="sm"
      disabled={!onApply || !answer?.evaluated || !change}
      onClick={() => change && onApply?.(change)}
    >
      {t("Apply")}
    </Button>
  );

  return (
    <div className={className} data-testid="impact-preview">
      <div className="flex flex-col gap-4">
        <section className="flex flex-col gap-3 rounded-xl border bg-card p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              value={kind}
              onValueChange={(v: string) => v && (setKind(v as Kind), setEditing(true))}
              aria-label={t("Kind of change")}
              disabled={!editing}
            >
              <ToggleGroupItem value="term_rule" className="text-xs">
                {t("Term rule")}
              </ToggleGroupItem>
              <ToggleGroupItem value="voice" className="text-xs">
                {t("Voice profile")}
              </ToggleGroupItem>
              <ToggleGroupItem value="move" className="text-xs">
                {t("Move a collection")}
              </ToggleGroupItem>
            </ToggleGroup>
            {!editing && (
              <div className="flex items-center gap-4">
                <Button size="sm" variant="outline" onClick={() => setEditing(true)}>
                  {t("Edit change")}
                </Button>
                {onApply ? (
                  apply
                ) : (
                  <SimpleTooltip
                    content={applyNote ?? t("A person applies the change through a change set")}
                  >
                    <span>{apply}</span>
                  </SimpleTooltip>
                )}
              </div>
            )}
          </div>
          <fieldset disabled={!editing} className="flex flex-wrap items-end gap-3">
            {form}
            {editing && (
              <Button size="sm" onClick={preview} disabled={!change || busy}>
                {t("Preview")}
              </Button>
            )}
          </fieldset>
        </section>

        {busy ? (
          <PaneSkeleton rows={4} />
        ) : error ? (
          <PaneError error={error} />
        ) : answer ? (
          <>
            <NoteStrip
              notes={[...(answer.unsupported ? [answer.unsupported] : []), ...answer.notes]}
              className="mb-0"
            />
            {answer.evaluated && (
              <>
                <ToggleGroup
                  type="single"
                  variant="outline"
                  size="sm"
                  value={onlyChanged ? "changed" : "all"}
                  onValueChange={(v: string) => v && setOnlyChanged(v === "changed")}
                  aria-label={t("Rows to show")}
                  className="self-start"
                >
                  <ToggleGroupItem value="changed" className="text-xs">
                    {t("Affected")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="all" className="text-xs">
                    {t("All collections")}
                  </ToggleGroupItem>
                </ToggleGroup>
                <Result answer={answer} onlyChanged={onlyChanged} />
              </>
            )}
          </>
        ) : null}
      </div>
    </div>
  );
}
