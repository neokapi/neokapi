// The project map with zoom (Apache-2.0): the points first; tap a point to
// see its files, tap a file to open its page. The trail above the tiles is
// how far in the reader has gone.

import { useState } from "react";
import { Button, cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Focus } from "lucide-react";
import type { ContextDataSource } from "../source";
import type { RelationSubject } from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";
import { FocusTrail } from "./FocusTrail";
import { ProjectMap } from "./ProjectMap";
import { useMap } from "./useNav";

export interface ExploreMapProps {
  source: ContextDataSource;
  /** The project's name, the trail's first chip. */
  project: string;
  /** The point to start zoomed into, when a link carried one. */
  point?: string;
  /** Called when the zoom moves, so a surface can mirror it into its URL. */
  onZoom?: (point: string | undefined) => void;
  /** Open a node's Focus page: a point from its tile, a file from a zoomed tile. */
  onOpen: (ref: RelationSubject) => void;
  className?: string;
}

export function ExploreMap({ source, project, point, onZoom, onOpen, className }: ExploreMapProps) {
  const [zoom, setZoom] = useState<string | undefined>(point);
  const map = useMap(source, zoom === undefined ? undefined : { point: zoom, by: "document" });

  const move = (next: string | undefined) => {
    setZoom(next);
    onZoom?.(next);
  };

  const steps =
    zoom === undefined
      ? []
      : [{ ref: { kind: "point" as const, id: zoom }, label: zoom || t("Project default") }];

  return (
    <div className={cn("flex flex-col gap-3", className)} data-testid="explore-map">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <FocusTrail
          project={project}
          steps={steps}
          onOpen={(ref) => (ref ? onOpen(ref) : move(undefined))}
        />
        {zoom !== undefined && (
          <Button variant="outline" size="sm" onClick={() => onOpen({ kind: "point", id: zoom })}>
            <Focus className="size-3.5" aria-hidden />
            {t("Open this place")}
          </Button>
        )}
      </div>
      {map.loading ? (
        <PaneSkeleton rows={5} />
      ) : map.error ? (
        <PaneError error={map.error} />
      ) : map.data ? (
        <>
          <NoteStrip notes={map.data.notes} />
          <ProjectMap
            summary={map.data}
            onOpen={(tile) => {
              if (tile.ref.kind === "point") move(tile.ref.id);
              else if (tile.ref.kind === "document") onOpen({ kind: "document", id: tile.ref.id });
            }}
          />
        </>
      ) : null}
    </div>
  );
}
