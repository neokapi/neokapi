// The frame of a place: the row of its tabs, and the page under it. The page's
// command sits at the end of the row, so a page carries one small control
// rather than a chip of text.

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Check, Terminal } from "lucide-react";
import { Button, PlaceTabs, SimpleTooltip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import {
  markedTab,
  pageCommand,
  placeLabel,
  placeTabs,
  type Place,
  type TabFacts,
} from "../lib/places";
import { writeClipboardText } from "../lib/clipboard";
import { useHeatmap, type HeatmapScreen } from "../lib/heatmap";

export interface PlaceFrameProps {
  place: Place;
  /** The page on view. Absent, no tab is marked. */
  page?: string;
  /** What the picked project's tab has, or null with "All projects" picked. */
  facts: TabFacts | null;
  /** Open a page of the place, by its address. */
  onNavigate: (view: string) => void;
  /** Drawn at the end of the row, before the page's command. */
  actions?: ReactNode;
  /** The page has a heatmap, under this name. */
  heatmap?: HeatmapScreen;
  children: ReactNode;
}

export function PlaceFrame({
  place,
  page,
  facts,
  onNavigate,
  actions,
  heatmap,
  children,
}: PlaceFrameProps) {
  const area = useRef<HTMLDivElement>(null);
  useHeatmap(area, heatmap);
  const tabs = placeTabs(place, facts);
  const command = page ? pageCommand(place, page, facts) : undefined;
  return (
    <div data-slot="place" data-place={place} className="flex h-full min-h-0 flex-col">
      {/* A place with one page has nothing to choose between. */}
      {tabs.length > 1 && (
        <PlaceTabs
          label={placeLabel(place)}
          tabs={tabs}
          active={page && markedTab(place, page, !facts)}
          onSelect={(id) => onNavigate(`${place}:${id}`)}
          trailing={
            (actions || command) && (
              <>
                {actions}
                {command && <PageCommand key={command} command={command} />}
              </>
            )
          }
        />
      )}
      <div ref={area} className="min-h-0 flex-1 overflow-auto">
        {children}
      </div>
    </div>
  );
}

/** A page's command, as an icon that names it in a tooltip and copies it. */
export function PageCommand({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  return (
    <SimpleTooltip
      content={
        <span className="flex flex-col gap-0.5">
          <code translate="no" className="font-mono">
            {command}
          </code>
          <span className="opacity-70">{copied ? t("Copied") : t("Copy for the terminal")}</span>
        </span>
      }
    >
      <Button
        variant="ghost"
        size="icon"
        data-slot="page-command"
        data-command={command}
        aria-label={t("Copy {command} for the terminal", { command })}
        className="size-7 shrink-0 text-muted-foreground"
        onClick={() => {
          void writeClipboardText(command).then(() => setCopied(true));
        }}
      >
        {copied ? <Check className="size-3.5" /> : <Terminal className="size-3.5" />}
      </Button>
    </SimpleTooltip>
  );
}
