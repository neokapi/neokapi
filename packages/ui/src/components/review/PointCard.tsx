import { useState } from "react";
import { ChevronRight, Info, Lock, MapPin, Tag } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "../../lib/utils";
import { findingToneBadgeClass } from "../../lib/finding-severity";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Collapsible, CollapsibleContent } from "../ui/collapsible";
import { CoordinateChip } from "../ui/coordinate-chip";
import { SimpleTooltip } from "../ui/tooltip";
import { LayerCard } from "./LayerCard";
import type { ReviewPoint, TermRule } from "@neokapi/contract-types";
import type { ReviewTermHitView } from "./types";

/**
 * Which rules apply to a unit: the voice with its guidance and score, the term
 * rules, the terms its source matches, validity windows, and what could not be
 * read. The summary says where the unit sits, by product and channel.
 *
 * The point comes from core/review.Point. Term matches and scores are optional
 * host data. A row with nothing to say is left out, and so is the card.
 */

/** A rule marked advisory only reports. Everything else fails a check. */
function warnsOnly(rule: TermRule): boolean {
  return rule.advisory === true;
}

/**
 * One term rule bound at this point, drawn as context.
 *
 * The card says what the model was told about a word, so a rule is neutral
 * whether or not it fails: the bite ("blocks approval" / "warns only") reads in
 * the tooltip, and a do-not-translate rule is marked by a lock rather than by
 * a fill. Red belongs to the Checks card, where a finding says this unit broke
 * a rule. See packages/ui/docs/judgement-colours.md.
 */
export function TermRuleChip({ rule, index }: { rule: TermRule; index?: number }) {
  const bite = warnsOnly(rule) ? t("warns only") : t("blocks approval");
  const label = rule.do_not_translate ? `${t("do not translate")} · ${bite}` : bite;
  return (
    <SimpleTooltip content={rule.note ? `${label} · ${rule.note}` : label}>
      <span
        className="inline-flex items-center gap-1 rounded border border-border bg-muted/40 px-1 py-px font-mono text-[10px] text-foreground"
        data-slot="review-point-term"
        data-testid={index === undefined ? "point-term-rule" : `point-term-rule-${index}`}
        data-severity={warnsOnly(rule) ? "warns" : "blocks"}
        data-dnt={rule.do_not_translate ? "true" : undefined}
      >
        {rule.do_not_translate && (
          <Lock size={9} className="shrink-0 text-muted-foreground" aria-hidden />
        )}
        <span translate="no">{rule.term}</span>
        {rule.replacement ? (
          <>
            <span aria-hidden>&rarr;</span>
            <span translate="no">{rule.replacement}</span>
          </>
        ) : null}
      </span>
    </SimpleTooltip>
  );
}

/**
 * One term the source matches: the term, and the renderings the store mandates.
 * With `onInsert` each rendering is a button that writes it where the reader is
 * typing, and so is a name, which stays as it is.
 */
export function TermHitChip({
  hit,
  onInsert,
}: {
  hit: ReviewTermHitView;
  onInsert?: (rendering: string) => void;
}) {
  const insert = (words: string) => (
    <Button
      key={words}
      variant="outline"
      size="xs"
      className="h-auto px-0.5 py-0 font-mono text-[10px]"
      aria-label={t("Insert “{text}”", { text: words })}
      // The cursor stays where the reader is typing.
      onMouseDown={(e) => e.preventDefault()}
      onClick={() => onInsert?.(words)}
    >
      <span translate="no">{words}</span>
    </Button>
  );
  return (
    <span
      className="inline-flex flex-wrap items-center gap-1 rounded border border-border bg-muted/40 px-1 py-px font-mono text-[10px] text-foreground"
      title={hit.domain ? t("Domain: {domain}", { domain: hit.domain }) : undefined}
      data-slot="review-point-term-hit"
    >
      {hit.keep ? (
        <Lock
          size={9}
          className="shrink-0 text-muted-foreground"
          aria-label={t("do not translate")}
        />
      ) : (
        <Tag size={9} className="shrink-0 text-muted-foreground" aria-hidden />
      )}
      {hit.keep && onInsert ? insert(hit.term) : <span translate="no">{hit.term}</span>}
      {hit.renderings && hit.renderings.length > 0 && (
        <>
          <span aria-hidden>&rarr;</span>
          {onInsert ? (
            hit.renderings.map(insert)
          ) : (
            <span translate="no">{hit.renderings.join(", ")}</span>
          )}
        </>
      )}
    </span>
  );
}

/**
 * The unit's voice score against the bar it is held to.
 *
 * A score below the bar is a verdict on this unit, so it takes the tone a
 * failing finding takes; a score that clears the bar is context and stays
 * muted. An unscored unit reads as the bar alone.
 */
export function VoiceScoreChip({ score, bar }: { score?: number; bar: number }) {
  const below = score !== undefined && score < bar;
  return (
    <span
      className={cn(
        "rounded-full border px-2 py-0.5 text-[11px] tabular-nums",
        below
          ? findingToneBadgeClass("destructive")
          : "border-border bg-card text-muted-foreground",
      )}
      data-slot="review-point-voice-score"
      data-testid="point-voice-score"
      data-below-bar={below ? "true" : undefined}
      title={
        score === undefined
          ? t("The lowest voice score this profile accepts. This block has not been scored.")
          : t("The block's latest voice score against the bar its profile sets.")
      }
    >
      {score === undefined ? t("Bar {bar}", { bar }) : t("Voice {score} of {bar}", { score, bar })}
    </span>
  );
}

export interface PointCardProps {
  point?: ReviewPoint;
  /** The terms the source matches, where the host looks them up. */
  termHits?: ReviewTermHitView[];
  /** Writes a term's rendering where the reader is typing. Absent while they are not. */
  onInsertTerm?: (rendering: string) => void;
  /** The unit's latest voice score and the lowest the profile accepts, where the host scores. */
  voiceScore?: number;
  voiceBar?: number;
  defaultOpen?: boolean;
  testId?: string;
  className?: string;
}

/** How many term rules the card draws before the rest go behind a toggle. The
 *  rules bearing on this unit's own wording lead the list, so the first few are
 *  the ones a reviewer is looking for. */
const RULES_SHOWN = 8;

export function PointCard({
  point,
  termHits,
  onInsertTerm,
  voiceScore,
  voiceBar,
  defaultOpen,
  testId,
  className,
}: PointCardProps) {
  const [guideOpen, setGuideOpen] = useState(false);
  const [rulesOpen, setRulesOpen] = useState(false);

  const coordinates = Object.entries(point?.coordinates ?? {}).filter(([, v]) => v);
  const rules = point?.term_rules ?? [];
  const shown = rulesOpen ? rules : rules.slice(0, RULES_SHOWN);
  const hidden = rules.length - shown.length;
  const total = Math.max(point?.terms_total ?? 0, rules.length);
  const capped = total > rules.length;
  const profiles = point?.profiles ?? [];
  const notes = point?.notes ?? [];
  const voice = point?.voice;
  const hits = termHits ?? [];
  if (
    !point ||
    !(voice || rules.length > 0 || hits.length > 0 || profiles.length > 0 || notes.length > 0)
  ) {
    return null;
  }

  const summary = (
    <>
      {point.ref && (
        <span className="font-medium text-foreground" translate="no" data-slot="review-point-ref">
          {point.ref}
        </span>
      )}
      {point.collection && (
        <Badge variant="outline" className="text-[11px]" data-testid="point-collection">
          <span translate="no">{point.collection}</span>
        </Badge>
      )}
      {coordinates.map(([axis, value]) => (
        <CoordinateChip
          key={axis}
          axis={axis}
          value={value}
          data-slot="review-point-coordinate"
          data-testid={`point-coordinate-${axis}`}
        />
      ))}
    </>
  );

  return (
    <LayerCard
      title={t("Rules here")}
      icon={<MapPin size={12} className="mt-0.5 shrink-0 text-muted-foreground" aria-hidden />}
      summary={point.ref || point.collection || coordinates.length > 0 ? summary : undefined}
      dataSlot="review-point"
      testId={testId}
      toggleLabel={t("Which rules apply here")}
      defaultOpen={defaultOpen}
      className={className}
    >
      <div className="space-y-1.5" data-testid="review-point">
        {voice && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="text-muted-foreground">{t("Voice")}</span>
            <span
              className="font-medium"
              translate="no"
              data-slot="review-point-voice"
              data-testid="point-profile-name"
            >
              {voice.name}
            </span>
            {voice.source && (
              <span className="font-mono text-[10px] text-muted-foreground" translate="no">
                {voice.source}
              </span>
            )}
            {voiceBar !== undefined && <VoiceScoreChip score={voiceScore} bar={voiceBar} />}
            {voice.guide && (
              <Button
                variant="ghost"
                size="xs"
                className="h-5 gap-1 px-1 text-[11px] text-muted-foreground"
                onClick={() => setGuideOpen((v) => !v)}
                aria-expanded={guideOpen}
                data-slot="review-point-guide-toggle"
                data-testid="point-guidance-toggle"
              >
                <ChevronRight
                  size={12}
                  className={guideOpen ? "rotate-90 transition-transform" : "transition-transform"}
                />
                {t("Guidance the model was given")}
              </Button>
            )}
          </div>
        )}

        {voice?.guide && (
          <Collapsible open={guideOpen}>
            <CollapsibleContent>
              <pre
                className="max-h-56 overflow-auto whitespace-pre-wrap rounded-md border bg-muted/40 p-2 text-[11px] leading-snug"
                data-slot="review-point-guide"
                data-testid="point-guidance"
              >
                {voice.guide}
              </pre>
            </CollapsibleContent>
          </Collapsible>
        )}

        {rules.length > 0 && (
          <div
            className="flex flex-wrap items-center gap-x-2 gap-y-1"
            data-testid="point-term-rules"
          >
            <span className="text-muted-foreground">{t("Terms")}</span>
            {shown.map((rule, i) => (
              <TermRuleChip key={`${rule.term}-${i}`} rule={rule} index={i} />
            ))}
            {hidden > 0 && (
              <Button
                variant="ghost"
                size="xs"
                className="h-5 px-1 text-[11px] text-muted-foreground"
                onClick={() => setRulesOpen(true)}
                data-slot="review-point-terms-more"
              >
                {t("{count} more", { count: hidden })}
              </Button>
            )}
            {capped && (
              <span
                className="text-[11px] text-muted-foreground"
                data-slot="review-point-terms-total"
              >
                {t("{shown} of {total} rules bound here", {
                  shown: rules.length,
                  total,
                })}
              </span>
            )}
          </div>
        )}

        {hits.length > 0 && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1" data-testid="point-terms">
            <span className="text-muted-foreground">{t("Matched")}</span>
            {hits.map((hit, i) => (
              <TermHitChip key={`${hit.term}-${i}`} hit={hit} onInsert={onInsertTerm} />
            ))}
          </div>
        )}

        {profiles.length > 0 && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="text-muted-foreground">{t("Valid")}</span>
            {profiles.map((p) => (
              <span
                key={`${p.name}-${p.valid_from ?? ""}`}
                className="rounded bg-muted px-1 text-[11px] text-muted-foreground"
                data-slot="review-point-profile"
              >
                <span translate="no">{p.name}</span> · {p.state}
                {p.valid_from || p.valid_to
                  ? ` · ${p.valid_from ?? "…"} → ${p.valid_to ?? "…"}`
                  : ""}
              </span>
            ))}
          </div>
        )}

        {notes.length > 0 && (
          <ul className="space-y-0.5" data-slot="review-point-notes">
            {notes.map((note, i) => (
              <li key={i} className="flex items-start gap-1 text-[11px] text-muted-foreground">
                <Info size={11} className="mt-0.5 shrink-0" />
                <span>{note}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </LayerCard>
  );
}
