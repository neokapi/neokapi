// The Why panel (Apache-2.0): how governance resolved for a block, one aspect
// at a time. Each resolved aspect lists the bindings checked, finest first,
// and marks the one that won. An aspect this venue cannot trace says so and
// why; an aspect not built yet names its issue.

import { Badge, SectionHeading, cn } from "@neokapi/ui-primitives";
import { useResource } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import { Check } from "lucide-react";
import type { ContextDataSource } from "../source";
import type { ExplainAnswer, ExplainAspect, ExplainLayer } from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";
import { pointAxes } from "./model";

export interface WhyPanelProps {
  source: ContextDataSource;
  /** The block's content key. */
  block: string;
  className?: string;
}

function aspectLabel(aspect: ExplainAspect["aspect"]): string {
  switch (aspect) {
    case "voice":
      return t("Voice profile");
    case "terms":
      return t("Terms");
    case "constraints":
      return t("Limits");
    case "span_rules":
      return t("Span rules");
  }
}

function layerState(state: ExplainLayer["state"]): string {
  switch (state) {
    case "governs":
      return t("Won");
    case "out_of_window":
      return t("Out of its window");
    case "not_reached":
      return t("Not reached");
    case "layered":
      return t("Adds to it");
  }
}

/** The constraint in force, as labelled values. */
function ConstraintFacts({ c }: { c: NonNullable<ExplainAspect["constraint"]> }) {
  const facts: { name: string; value: string }[] = [];
  if (c.max_chars !== undefined)
    facts.push({ name: t("Max characters"), value: String(c.max_chars) });
  if (c.max_lines !== undefined) facts.push({ name: t("Max lines"), value: String(c.max_lines) });
  if (c.kind) facts.push({ name: t("Kind"), value: c.kind });
  if (c.modality) facts.push({ name: t("Modality"), value: c.modality });
  for (const [locale, n] of Object.entries(c.allowance ?? {})) {
    facts.push({ name: locale, value: `+${n}%` });
  }
  if (!facts.length) return null;
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[11px]">
      {facts.map((f) => (
        <div key={f.name} className="contents">
          <dt className="text-muted-foreground">{f.name}</dt>
          <dd className="tabular-nums">{f.value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Aspect({ aspect }: { aspect: ExplainAspect }) {
  return (
    <section className="flex flex-col gap-1.5" data-testid="why-aspect" data-aspect={aspect.aspect}>
      <div className="flex items-center justify-between gap-2">
        <SectionHeading>{aspectLabel(aspect.aspect)}</SectionHeading>
        {aspect.status === "unavailable" && (
          <Badge variant="outline" className="font-normal text-muted-foreground">
            {t("Not available here")}
          </Badge>
        )}
        {aspect.status === "not_built" && (
          <Badge variant="outline" className="font-normal text-muted-foreground">
            {aspect.issue
              ? t("Not built yet (#{issue})", { issue: aspect.issue })
              : t("Not built yet")}
          </Badge>
        )}
      </div>
      {aspect.status === "resolved" && aspect.binding && (
        <p className="text-sm" translate="no">
          {aspect.binding}
        </p>
      )}
      {aspect.constraint && <ConstraintFacts c={aspect.constraint} />}
      {aspect.status === "resolved" && (aspect.layers?.length ?? 0) > 0 && (
        <ol className="flex flex-col gap-1">
          {aspect.layers!.map((layer, i) => {
            const won = layer.state === "governs";
            const axes = pointAxes(layer.point);
            return (
              <li
                key={`${layer.field}:${i}`}
                className={cn(
                  "flex items-start gap-2 rounded-md border px-2 py-1.5 text-[11px]",
                  won
                    ? "border-foreground/30 bg-muted"
                    : "border-transparent text-muted-foreground",
                )}
              >
                <span className="mt-0.5 size-3.5 shrink-0">
                  {won && <Check className="size-3.5" aria-hidden />}
                </span>
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-mono" title={layer.field}>
                    {layer.field}
                  </span>
                  <span className="truncate">
                    {[axes.map((a) => a.value).join(" / ") || t("project default"), layer.binding]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                </span>
                <span className="shrink-0">{layerState(layer.state)}</span>
              </li>
            );
          })}
        </ol>
      )}
      {aspect.note && <p className="text-[11px] text-muted-foreground">{aspect.note}</p>}
    </section>
  );
}

export function WhyPanel({ source, block, className }: WhyPanelProps) {
  const { data, loading, error } = useResource<ExplainAnswer | null>(
    () => (source.explain ? source.explain({ block }) : null),
    [source, block],
  );
  if (!source.explain) return null;
  return (
    <aside
      className={cn("flex flex-col gap-4 rounded-xl border bg-card p-4", className)}
      aria-label={t("Why")}
      data-testid="why-panel"
    >
      <h2 className="text-sm font-semibold">{t("Why")}</h2>
      {loading ? (
        <PaneSkeleton rows={4} />
      ) : error ? (
        <PaneError error={error} />
      ) : data ? (
        <>
          <NoteStrip notes={data.notes ?? []} className="mb-0" />
          {data.aspects.map((a) => (
            <Aspect key={a.aspect} aspect={a} />
          ))}
        </>
      ) : null}
    </aside>
  );
}
