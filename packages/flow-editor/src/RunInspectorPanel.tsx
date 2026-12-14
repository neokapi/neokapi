// RunInspectorPanel — the per-step run inspector shown when a node is
// selected while a trace is loaded. It teaches the content model: for every
// block that passed through the step it shows the text before/after and the
// stand-off delta — which overlays (segmentation, term, entity, qa) and block
// annotations this tool ADDED or consumed — with the spans expandable down to
// covered text + payload note (AD-002).

import { useState } from "react";
import { ChevronDown, ChevronRight, Pencil } from "lucide-react";
import { Button, ScrollArea, PanelHeader, SimpleTooltip, cn } from "@neokapi/ui-primitives";
import type { FlowTrace, OverlaySnapshot, PartSnapshot } from "./traceTypes";
import { partsThroughStep, snapshotDelta, type PartTransition } from "./traceSelectors";
import { getPortType as portStyle } from "./portTypes";
import { t } from "@neokapi/i18n-react/runtime";

export interface RunInspectorPanelProps {
  trace: FlowTrace;
  stepToolCounts: number[];
  stepIndex: number;
  stepLabel: string;
  /** Switch the panel to the tool's configuration. */
  onConfigure?: () => void;
  onClose: () => void;
}

/** Chip for one overlay delta entry, colored by port type. */
function OverlayChip({ type, spans, removed }: { type: string; spans: number; removed?: boolean }) {
  const style = portStyle(type);
  return (
    <SimpleTooltip
      content={
        removed ? `${spans} ${type} span(s) consumed/dropped` : `${spans} ${type} span(s) added`
      }
    >
      <span
        className={cn(
          "inline-flex items-center gap-0.5 rounded px-1 py-px font-mono text-[9px] font-semibold",
          removed && "line-through opacity-60",
        )}
        style={{ background: `${style.color}1f`, color: style.color }}
      >
        {removed ? "−" : "+"}
        {spans} {type}
      </span>
    </SimpleTooltip>
  );
}

/** Expandable list of an overlay's spans (covered text + payload note). */
function OverlaySpans({ overlay }: { overlay: OverlaySnapshot }) {
  const style = portStyle(overlay.type);
  return (
    <div className="mt-1 flex flex-col gap-0.5">
      {(overlay.spans ?? []).map((s, i) => (
        <div key={i} className="flex items-baseline gap-1 text-[10px] leading-snug">
          <span className="font-mono text-[9px] text-muted-foreground">
            {s.start}–{s.end}
          </span>
          <span
            className="rounded-sm px-0.5"
            style={{ background: `${style.color}24`, color: "var(--foreground)" }}
          >
            {s.text || "(empty)"}
          </span>
          {s.note && <span className="text-[9px] text-muted-foreground">{s.note}</span>}
        </div>
      ))}
    </div>
  );
}

/** One block's transition through the step. */
function TransitionRow({ t }: { t: PartTransition }) {
  const [open, setOpen] = useState(false);
  const delta = snapshotDelta(t.before, t.after);
  const afterOverlays = t.after.detail?.overlays ?? [];
  const hasStandoff =
    delta.addedOverlays.length > 0 ||
    delta.removedOverlays.length > 0 ||
    delta.addedAnnotations.length > 0 ||
    delta.removedAnnotations.length > 0;

  return (
    <div className="mb-2 rounded-md border border-border p-2">
      <button
        type="button"
        className="flex w-full cursor-pointer items-center gap-1 border-0 bg-transparent p-0 text-left"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
      >
        {open ? (
          <ChevronDown size={10} className="shrink-0 text-muted-foreground" />
        ) : (
          <ChevronRight size={10} className="shrink-0 text-muted-foreground" />
        )}
        <span className="truncate text-[10px] text-muted-foreground">{t.before.summary}</span>
      </button>

      {/* Text changes */}
      {delta.sourceChanged && (
        <div className="mt-1">
          <div className="text-[9px] font-semibold text-muted-foreground">SOURCE REWRITTEN</div>
          <div className="text-[10px] leading-snug text-muted-foreground line-through opacity-60">
            {t.before.source_text}
          </div>
          <div className="text-[11px] leading-snug text-foreground">{t.after.source_text}</div>
        </div>
      )}
      {delta.targetChanged && (
        <div className="mt-1">
          <div className="text-[9px] font-semibold text-muted-foreground">TARGET</div>
          {t.before.target_text && (
            <div className="text-[10px] leading-snug text-muted-foreground line-through opacity-60">
              {t.before.target_text}
            </div>
          )}
          <div className="text-[11px] leading-snug text-foreground">
            {t.after.target_text || "(empty)"}
          </div>
        </div>
      )}

      {/* Stand-off delta: what this tool attached or consumed. */}
      {hasStandoff && (
        <div className="mt-1.5 flex flex-wrap items-center gap-1">
          {delta.addedOverlays.map((o, i) => (
            <OverlayChip key={`a${i}`} type={o.type} spans={o.spans} />
          ))}
          {delta.removedOverlays.map((o, i) => (
            <OverlayChip key={`r${i}`} type={o.type} spans={o.spans} removed />
          ))}
          {delta.addedAnnotations.map((k) => (
            <SimpleTooltip key={`an-${k}`} content={`Block annotation "${k}" added by this step`}>
              <span className="rounded bg-secondary px-1 py-px font-mono text-[9px] text-muted-foreground">
                +{k}
              </span>
            </SimpleTooltip>
          ))}
          {delta.removedAnnotations.map((k) => (
            <SimpleTooltip key={`rm-${k}`} content={`Block annotation "${k}" removed by this step`}>
              <span className="rounded bg-secondary px-1 py-px font-mono text-[9px] text-muted-foreground line-through opacity-60">
                −{k}
              </span>
            </SimpleTooltip>
          ))}
        </div>
      )}
      {!hasStandoff && !delta.sourceChanged && !delta.targetChanged && (
        <div className="mt-1 text-[10px] italic text-muted-foreground">
          passed through unchanged
        </div>
      )}

      {/* Expanded: the block's full stand-off state after this step. */}
      {open && (
        <div className="mt-2 border-t border-border pt-1.5">
          <div className="text-[9px] font-semibold text-muted-foreground">
            OVERLAYS AFTER THIS STEP
          </div>
          {afterOverlays.length === 0 && (
            <div className="text-[10px] italic text-muted-foreground">none</div>
          )}
          {afterOverlays.map((o, i) => (
            <div key={i} className="mt-1">
              <span
                className="font-mono text-[9px] font-semibold"
                style={{ color: portStyle(o.type).color }}
              >
                {o.type}
              </span>
              <span className="ml-1 text-[9px] text-muted-foreground">on {o.side}</span>
              <OverlaySpans overlay={o} />
            </div>
          ))}
          {(t.after.detail?.annotations?.length ?? 0) > 0 && (
            <div className="mt-1.5">
              <div className="text-[9px] font-semibold text-muted-foreground">ANNOTATIONS</div>
              {t.after.detail!.annotations!.map((a) => (
                <div key={a.key} className="text-[10px] leading-snug">
                  <span className="font-mono text-[9px]">{a.key}</span>
                  {a.summary && <span className="ml-1 text-muted-foreground">{a.summary}</span>}
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export function RunInspectorPanel({
  trace,
  stepToolCounts,
  stepIndex,
  stepLabel,
  onConfigure,
  onClose,
}: RunInspectorPanelProps) {
  const transitions = partsThroughStep(trace, stepToolCounts, stepIndex).filter(
    (tr) => tr.before.type === "Block",
  );

  return (
    <div
      className="flex h-full flex-col overflow-hidden border-l border-border bg-background"
      style={{ width: "min(300px, calc(100vw - 2rem))" }}
    >
      <PanelHeader className="flex-col items-start gap-0.5 py-2.5">
        <div className="flex w-full items-center justify-between">
          <div className="text-[11px] font-semibold text-foreground">Run inspector</div>
          <div className="flex items-center gap-1">
            {onConfigure && (
              <SimpleTooltip content="Edit this step's configuration">
                <Button
                  variant="ghost"
                  size="xs"
                  className="h-5 px-1.5 text-[9px]"
                  onClick={onConfigure}
                >
                  <Pencil size={9} className="mr-0.5" /> Configure
                </Button>
              </SimpleTooltip>
            )}
            <Button variant="ghost" size="xs" className="h-5 px-1.5 text-[9px]" onClick={onClose}>
              Close
            </Button>
          </div>
        </div>
        <div className="text-[10px] text-muted-foreground">
          {stepLabel} ·{" "}
          {t("{count, plural, one {# block} other {# blocks}}", { count: transitions.length })}
        </div>
      </PanelHeader>

      <ScrollArea className="flex-1">
        <div className="px-3 py-2">
          {transitions.length === 0 && (
            <div className="py-5 text-center text-[11px] italic text-muted-foreground">
              No blocks passed through this step in the last run.
            </div>
          )}
          {transitions.map((tr) => (
            <TransitionRow key={tr.partId} t={tr} />
          ))}
        </div>
      </ScrollArea>
    </div>
  );
}

// Re-exported so hosts can show a quick textual summary elsewhere if needed.
export type { PartSnapshot };
