// Explore's Focus mode (Apache-2.0): one node's page, made of shelves, with the
// project map docked beside it and the current place outlined. On a source
// that answers slices the docked map keeps the slice the Map view stood at.
// With no node it is the project map itself.

import type { ReactNode } from "react";
import { EmptyState, cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { ScopeTuple } from "../scope";
import type {
  MapTile,
  NavItem,
  NeighboursAnswer,
  RedraftResult,
  RelationSubject,
  Shelf,
} from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";
import { BlockFocus } from "./BlockFocus";
import { DockedSlice } from "./DockedSlice";
import { ExploreMap } from "./ExploreMap";
import { DecisionFocus } from "./DecisionFocus";
import { WhyPanel } from "./WhyPanel";
import { FocusTrail } from "./FocusTrail";
import { NodeCard } from "./NodeCard";
import { PointFocus } from "./PointFocus";
import { ProjectMap } from "./ProjectMap";
import { ShelfCard } from "./ShelfCard";
import { TermFocus } from "./TermFocus";
import { VoiceFocus } from "./VoiceFocus";
import { trailOf } from "./model";
import type { SliceState } from "./slice";
import { OpenInDocument, type TextLink } from "../textLink";
import { useMap, useNeighbours, useShelfPager } from "./useNav";

export interface FocusPageProps {
  source: ContextDataSource;
  /** The node the page is about; absent for the project map. */
  node?: RelationSubject;
  /** The project's name, the trail's first chip. */
  project: string;
  /** Where the page stands, for reads that take a scope. */
  scope: ScopeTuple;
  /** Open a node's page, or the project map for undefined. */
  onOpen: (ref: RelationSubject | undefined) => void;
  /** The page's actions for a subject, such as Pin. */
  actions?: (subject: NavItem) => ReactNode;
  /** Docked at the page's trailing edge, such as the Why panel. */
  aside?: (subject: NavItem) => ReactNode;
  /** Hand a decision back to a person, from its decided-under page. */
  onSendBack?: (decision: NavItem) => void;
  /** Draft a decision's translation again under the context now. */
  onRedraft?: (decision: NavItem) => Promise<RedraftResult | void> | void;
  /** Draws the link to a text in its document. */
  link: TextLink;
  /** The slice of the project map the docked map keeps, on a source that answers slices. */
  slice?: SliceState;
  /** Go to the Map view at a slice, from a tile of the docked map. */
  onSlice?: (slice: SliceState) => void;
  className?: string;
}

/** The point a node sits at, for outlining it on the docked map. */
function currentPoint(answer: NeighboursAnswer | null | undefined, node?: RelationSubject) {
  if (node?.kind === "point") return node.id;
  // A node at the project default carries no point; the default tile is its place.
  if (!answer) return undefined;
  const placed = ["block", "document", "collection"].includes(answer.subject.ref.kind);
  return answer.subject.point ?? (placed ? "" : undefined);
}

function openTile(tile: MapTile, onOpen: (ref: RelationSubject) => void) {
  if (tile.ref.kind === "kind" || tile.ref.kind === "coordinate") return;
  onOpen({ kind: tile.ref.kind, id: tile.ref.id, label: tile.ref.label });
}

/** The project map docked at the page's leading edge. */
function DockedMap({
  source,
  current,
  onOpen,
}: {
  source: ContextDataSource;
  current?: string;
  onOpen: (ref: RelationSubject) => void;
}) {
  const map = useMap(source);
  if (!source.map) return null;
  return (
    <aside className="flex flex-col gap-2" aria-label={t("Project map")}>
      {map.loading ? (
        <PaneSkeleton rows={4} />
      ) : map.error ? (
        <PaneError error={map.error} />
      ) : map.data ? (
        <ProjectMap
          summary={map.data}
          current={current}
          compact
          onOpen={(tile) => openTile(tile, onOpen)}
        />
      ) : null}
    </aside>
  );
}

/** A node of a kind with no page of its own: its card and every shelf. */
function NodeFocus({
  answer,
  onOpen,
  pager,
  actions,
  link,
}: {
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
  link: TextLink;
}) {
  const { ref } = answer.subject;
  return (
    <div className="flex flex-col gap-4">
      <NodeCard
        subject={answer.subject}
        actions={
          <>
            {ref.kind === "document" && <OpenInDocument place={{ doc: ref.id }} link={link} />}
            {actions}
          </>
        }
        stats={
          answer.subject.weight
            ? [{ id: "blocks", value: answer.subject.weight, label: t("blocks") }]
            : undefined
        }
      />
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        {answer.shelves.map((shelf) => (
          <ShelfCard
            key={shelf.relation}
            shelf={shelf}
            subject={answer.subject.ref.kind}
            onOpen={onOpen}
            loadMore={pager?.(shelf.relation)}
          />
        ))}
      </div>
    </div>
  );
}

export function FocusPage({
  source,
  node,
  project,
  scope,
  onOpen,
  actions,
  aside,
  onSendBack,
  onRedraft,
  link,
  slice,
  onSlice,
  className,
}: FocusPageProps) {
  const { data, loading, error } = useNeighbours(source, node);
  const pager = useShelfPager(source, node);
  const map = useMap(source, undefined, !node && !source.mapSlice);
  const open = (ref: RelationSubject) => onOpen(ref);

  if (!source.neighbours) {
    return (
      <EmptyState title={t("This surface cannot walk the context graph")} className={className} />
    );
  }

  // No node: the project map is the page.
  if (!node && source.mapSlice) {
    return (
      <ExploreMap
        source={source}
        project={project}
        slice={slice}
        onSlice={onSlice}
        onOpen={open}
        className={cn("flex flex-col gap-4", className)}
      />
    );
  }
  if (!node) {
    return (
      <div className={cn("flex flex-col gap-4", className)} data-testid="focus-page">
        <FocusTrail project={project} steps={[]} onOpen={onOpen} />
        {map.loading ? (
          <PaneSkeleton rows={6} />
        ) : map.error ? (
          <PaneError error={map.error} />
        ) : map.data ? (
          <>
            <NoteStrip notes={map.data.notes} />
            <ProjectMap summary={map.data} onOpen={(tile) => openTile(tile, open)} />
          </>
        ) : null}
      </div>
    );
  }

  const subject = data?.subject;
  const steps = subject ? trailOf(subject) : [{ ref: node, label: node.label || node.id }];
  const subjectActions = subject && actions ? actions(subject) : undefined;

  let body: ReactNode;
  if (loading && !data) {
    body = <PaneSkeleton rows={6} />;
  } else if (error) {
    body = <PaneError error={error} />;
  } else if (data) {
    switch (data.subject.ref.kind) {
      case "block":
        body = (
          <BlockFocus
            source={source}
            answer={data}
            onOpen={open}
            pager={pager}
            actions={subjectActions}
            link={link}
          />
        );
        break;
      case "concept":
        body = (
          <TermFocus
            source={source}
            answer={data}
            scope={scope}
            onOpen={open}
            pager={pager}
            actions={subjectActions}
            link={link}
          />
        );
        break;
      case "voice":
        body = <VoiceFocus answer={data} onOpen={open} pager={pager} actions={subjectActions} />;
        break;
      case "point":
        body = (
          <PointFocus
            source={source}
            answer={data}
            onOpen={open}
            pager={pager}
            actions={subjectActions}
          />
        );
        break;
      case "decision":
        body = (
          <DecisionFocus
            source={source}
            answer={data}
            onOpen={open}
            pager={pager}
            actions={subjectActions}
            onSendBack={onSendBack ? () => onSendBack(data.subject) : undefined}
            onRedraft={onRedraft ? () => onRedraft(data.subject) : undefined}
            link={link}
          />
        );
        break;
      default:
        body = (
          <NodeFocus
            answer={data}
            onOpen={open}
            pager={pager}
            actions={subjectActions}
            link={link}
          />
        );
    }
  }

  // A block's page docks the Why panel unless the surface brings its own.
  let side: ReactNode;
  if (subject && aside) side = aside(subject);
  else if (subject?.ref.kind === "block" && source.explain) {
    side = <WhyPanel source={source} block={subject.ref.id} />;
  }

  return (
    <div className={cn("flex flex-col gap-4", className)} data-testid="focus-page">
      <FocusTrail project={project} steps={steps} onOpen={onOpen} />
      {data && <NoteStrip notes={data.notes} />}
      <div
        className={cn(
          "grid items-start gap-4 lg:grid-cols-[14rem_minmax(0,1fr)]",
          side && "xl:grid-cols-[14rem_minmax(0,1fr)_20rem]",
        )}
      >
        <div className="hidden lg:block lg:sticky lg:top-4">
          {source.mapSlice ? (
            <DockedSlice
              source={source}
              slice={slice}
              node={node}
              subject={subject}
              onOpen={open}
              onSlice={onSlice}
            />
          ) : (
            <DockedMap source={source} current={currentPoint(data, node)} onOpen={open} />
          )}
        </div>
        <div className="@container min-w-0">{body}</div>
        {side && <div className="min-w-0 xl:sticky xl:top-4">{side}</div>}
      </div>
    </div>
  );
}
