// A decision's page, "decided under" (Apache-2.0): what governed when the
// decision was made beside what governs now, rule by rule, the operations
// recorded since, and what a re-draft would receive. A venue that cannot
// reconstruct the context at the decision's instant says so, and every row
// it cannot answer reads "Not available here" rather than a guess.

import type { ReactNode } from "react";
import { Badge, Button, SimpleTooltip, When, cn } from "@neokapi/ui-primitives";
import { useResource } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type {
  ContextChange,
  DecisionContextAnswer,
  GoverningContext,
  NeighboursAnswer,
  RelationSubject,
  Shelf,
} from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";

export interface DecisionFocusProps {
  source: ContextDataSource;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  /** Hand the decision back to a person. Absent, the button is drawn disabled. */
  onSendBack?: () => void;
  /** Draft the translation again under the context now. Absent, drawn disabled. */
  onRedraft?: () => void;
  actions?: ReactNode;
}

type Rule = ContextChange["aspect"];
const RULES: Rule[] = ["point", "voice", "terms", "constraints"];

function ruleLabel(rule: Rule): string {
  switch (rule) {
    case "point":
      return t("Place");
    case "voice":
      return t("Voice profile");
    case "terms":
      return t("Terms");
    case "constraints":
      return t("Limits");
  }
}

/** One rule's value in a governing context, or undefined when the context does not carry it. */
function ruleValue(ctx: GoverningContext | undefined, rule: Rule): string | undefined {
  if (!ctx) return undefined;
  switch (rule) {
    case "point":
      return ctx.point || t("project default");
    case "voice":
      return ctx.voice ? `${ctx.voice.name ?? ctx.voice.id} r${ctx.voice.revision ?? "?"}` : "–";
    case "terms":
      return ctx.term_store ? `${ctx.term_store} · ${ctx.terms}` : String(ctx.terms);
    case "constraints":
      return undefined;
  }
}

function checkBadge(check: DecisionContextAnswer["check"]) {
  switch (check) {
    case "matches":
      return <Badge variant="outline">{t("Context matches the record")}</Badge>;
    case "differs":
      return <Badge variant="warning">{t("Context has moved")}</Badge>;
    case "unrecorded":
      return <Badge variant="outline">{t("No fingerprint recorded")}</Badge>;
    case "unavailable":
      return (
        <Badge variant="outline" className="text-muted-foreground">
          {t("Not reconstructed here")}
        </Badge>
      );
  }
}

function Unavailable() {
  return <span className="text-muted-foreground">{t("Not available here")}</span>;
}

function DecidedUnder({ ctx }: { ctx: DecisionContextAnswer }) {
  const moved = new Map(ctx.changes.map((c) => [c.aspect, c]));
  return (
    <section
      className="flex min-w-0 flex-col gap-2 rounded-xl border bg-card p-3"
      data-testid="decided-under"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
          {t("Decided under")}
        </h3>
        {checkBadge(ctx.check)}
      </div>
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead>
            <tr className="text-left text-[11px] text-muted-foreground">
              <th className="py-1.5 pr-3 font-medium">{t("Rule")}</th>
              <th className="py-1.5 pr-3 font-medium">{t("At approval")}</th>
              <th className="py-1.5 pr-3 font-medium">{t("Now")}</th>
              <th className="py-1.5 font-medium">{t("Moved")}</th>
            </tr>
          </thead>
          <tbody>
            {RULES.map((rule) => {
              const change = moved.get(rule);
              const then = change?.from ?? ruleValue(ctx.then, rule);
              const now = change?.to ?? ruleValue(ctx.now, rule);
              const known = ctx.then !== undefined && ctx.now !== undefined;
              return (
                <tr key={rule} className="border-t" data-rule={rule}>
                  <td className="py-2 pr-3">{ruleLabel(rule)}</td>
                  <td className="py-2 pr-3" translate="no">
                    {then ?? <Unavailable />}
                  </td>
                  <td className="py-2 pr-3" translate="no">
                    {now ?? <Unavailable />}
                  </td>
                  <td className="py-2">
                    {change ? (
                      <Badge variant="warning">{t("Moved")}</Badge>
                    ) : known && then !== undefined ? (
                      <span className="text-muted-foreground">{t("Same")}</span>
                    ) : (
                      <Unavailable />
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {(ctx.then?.limits?.length ?? 0) > 0 && (
        <ul className="text-[11px] text-muted-foreground">
          {ctx.then!.limits!.map((l) => (
            <li key={l}>{l}</li>
          ))}
        </ul>
      )}
    </section>
  );
}

function Since({ ctx }: { ctx: DecisionContextAnswer }) {
  return (
    <section
      className="flex min-w-0 flex-col gap-2 rounded-xl border bg-card p-3"
      data-testid="moved-by"
    >
      <h3 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
        {t("What moved it")} <span className="font-normal normal-case">{ctx.since_total}</span>
      </h3>
      {ctx.since.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {ctx.check === "unavailable"
            ? t("This venue keeps no record of the operations since.")
            : t("No context operation since the decision.")}
        </p>
      ) : (
        <ul className="flex flex-col">
          {ctx.since.map((op) => (
            <li key={op.id} className="flex flex-col gap-0.5 border-t py-2 first:border-t-0">
              <span className="text-sm" translate="no">
                {[op.kind, op.subject].filter(Boolean).join(" · ")}
              </span>
              <span className="text-[11px] text-muted-foreground">
                <When iso={op.at} relative />
                {op.actor ? ` · ${op.actor}` : ""}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function RedraftReceives({ ctx }: { ctx: DecisionContextAnswer }) {
  const now = ctx.now;
  return (
    <section
      className="flex min-w-0 flex-col gap-2 rounded-xl border bg-card p-3"
      data-testid="redraft-receives"
    >
      <h3 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
        {t("A re-draft receives")}
      </h3>
      {now ? (
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
          {RULES.filter((r) => ruleValue(now, r) !== undefined).map((r) => (
            <div key={r} className="contents">
              <dt className="text-muted-foreground">{ruleLabel(r)}</dt>
              <dd translate="no">{ruleValue(now, r)}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <p className="text-xs text-muted-foreground">
          {t("This venue cannot say what governs now for this decision.")}
        </p>
      )}
    </section>
  );
}

function ActionButton({
  onClick,
  variant,
  children,
}: {
  onClick?: () => void;
  variant: "warning" | "default";
  children: ReactNode;
}) {
  const button = (
    <Button size="sm" variant={variant} onClick={onClick} disabled={!onClick}>
      {children}
    </Button>
  );
  return onClick ? (
    button
  ) : (
    <SimpleTooltip content={t("Not available on this venue yet")}>
      <span>{button}</span>
    </SimpleTooltip>
  );
}

export function DecisionFocus({
  source,
  answer,
  onOpen,
  pager,
  onSendBack,
  onRedraft,
  actions,
}: DecisionFocusProps) {
  const subject = answer.subject;
  const ctx = useResource<DecisionContextAnswer | null>(
    () => (source.decisionContext ? source.decisionContext(subject.ref.id) : null),
    [source, subject.ref.id],
  );
  const decision = ctx.data?.decision;

  const title = (
    <div className="flex flex-wrap items-center gap-2">
      <h2 className="text-base font-medium" translate="no">
        {subject.ref.label || subject.ref.id}
      </h2>
      {subject.locale && (
        <Badge variant="outline" className="font-mono font-normal" translate="no">
          {subject.locale}
        </Badge>
      )}
      {(decision?.review_state || subject.status) && (
        <Badge variant="secondary">{decision?.review_state || subject.status}</Badge>
      )}
    </div>
  );

  const buttons = (
    <div className="flex items-center gap-4">
      {actions}
      <ActionButton variant="warning" onClick={onSendBack}>
        {t("Send back")}
      </ActionButton>
      <ActionButton variant="default" onClick={onRedraft}>
        {t("Re-draft")}
      </ActionButton>
    </div>
  );

  return (
    <div className="flex flex-col gap-4">
      <NodeCard subject={subject} title={title} actions={buttons}>
        {decision && (
          <p className="text-[11px] text-muted-foreground">
            <When iso={decision.at} />
            {decision.governing_fingerprint && (
              <span className="ml-2 font-mono" translate="no">
                {decision.governing_fingerprint}
              </span>
            )}
          </p>
        )}
      </NodeCard>
      {!source.decisionContext ? null : ctx.loading ? (
        <PaneSkeleton rows={4} />
      ) : ctx.error ? (
        <PaneError error={ctx.error} />
      ) : ctx.data ? (
        <>
          <NoteStrip notes={ctx.data.notes ?? []} className="mb-0" />
          <div className={cn("grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3")}>
            <div className="@2xl:col-span-2">
              <DecidedUnder ctx={ctx.data} />
            </div>
            <RedraftReceives ctx={ctx.data} />
            <Since ctx={ctx.data} />
            {answer.shelves.map((shelf) => (
              <ShelfCard
                key={shelf.relation}
                shelf={shelf}
                subject="decision"
                onOpen={onOpen}
                loadMore={pager?.(shelf.relation)}
              />
            ))}
          </div>
        </>
      ) : null}
    </div>
  );
}
