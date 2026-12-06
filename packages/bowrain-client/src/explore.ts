/**
 * The navigation answers over a project's context graph (C-06), as the
 * server's `GET /:ws/:id/context/*` routes return them. The shapes are the
 * ones `@neokapi/context-explorer` declares for every venue, so a client draws
 * the same document `kapi context <verb> --json` prints.
 *
 * The readers here fill every list the server may leave out. A Go handler
 * writes a nil slice as `null`, and a client that persists its cache may hold
 * an answer from an older server; both read as an empty list.
 */

import type {
  DecisionContextAnswer,
  ExplainAnswer,
  MapSummary,
  NavItem,
  NeighboursAnswer,
  Shelf,
  SimilarAnswer,
  SimilarMode,
} from "@neokapi/context-explorer/types.ts";

export type {
  ContextChange,
  DecisionContextAnswer,
  ExplainAnswer,
  ExplainAspect,
  ExplainLayer,
  GoverningContext,
  MapSummary,
  NavDecision,
  MapTile,
  NavItem,
  NeighboursAnswer,
  NodeKind,
  RelationSubject,
  Shelf,
  SimilarAnswer,
  SimilarMode,
  TileHealth,
} from "@neokapi/context-explorer/types.ts";

/** One page of a shelf, as the neighbours route pages it. */
export interface ShelfQuery {
  /** Only this relation's shelf. */
  relation?: string;
  limit?: number;
  offset?: number;
}

/** How the project map is laid out: every point, or one point by file or kind. */
export interface MapQuery {
  /** Zoom into this point, written `profile/channel`; "" is the project default. */
  point?: string;
  by?: "document" | "kind";
}

/**
 * One recorded use of a concept across the workspace
 * (`GET /:ws/context/concepts/:cid/projects`), as far as a client reads it.
 */
export interface ConceptUse {
  projectId: string;
  document?: string;
  blockId?: string;
  locale?: string;
  term?: string;
  status?: string;
  /** The use reached for a spelling the project discourages. */
  discouraged: boolean;
  occurrences: number;
  text?: string;
}

/** A concept's recorded uses in one project. */
export interface ConceptUses {
  uses: ConceptUse[];
  usesTotal: number;
  /** True when the answer is a floor: a use missing here was not reached. */
  partial: boolean;
}

/** The server's form of a concept's uses. */
export interface ServerConceptProjects {
  uses?:
    | {
        project_id: string;
        document?: string;
        block_id?: string;
        locale?: string;
        term?: string;
        status?: string;
        discouraged?: boolean;
        occurrences?: number;
        text?: string;
      }[]
    | null;
  uses_total?: number;
  partial?: boolean;
}

export function conceptUsesFromServer(body: ServerConceptProjects | null | undefined): ConceptUses {
  const uses = (body?.uses ?? []).map((u) => ({
    projectId: u.project_id,
    document: u.document || undefined,
    blockId: u.block_id || undefined,
    locale: u.locale || undefined,
    term: u.term || undefined,
    status: u.status || undefined,
    discouraged: u.discouraged ?? false,
    occurrences: u.occurrences ?? 0,
    text: u.text || undefined,
  }));
  return { uses, usesTotal: body?.uses_total ?? uses.length, partial: body?.partial ?? false };
}

function item(raw: NavItem | null | undefined): NavItem {
  return raw ?? { ref: { kind: "block", id: "" } };
}

/** A shelf with its items filled. */
export function shelfFromServer(raw: Shelf | null | undefined): Shelf {
  return {
    relation: raw?.relation ?? "",
    kind: raw?.kind ?? "block",
    total: raw?.total ?? 0,
    floor: raw?.floor,
    offset: raw?.offset,
    items: (raw?.items ?? []).map(item),
    note: raw?.note || undefined,
  };
}

export function neighboursFromServer(raw: NeighboursAnswer | null | undefined): NeighboursAnswer {
  return {
    subject: item(raw?.subject),
    shelves: (raw?.shelves ?? []).map(shelfFromServer),
    notes: raw?.notes ?? [],
  };
}

export function similarFromServer(
  raw: SimilarAnswer | null | undefined,
  mode: SimilarMode,
): SimilarAnswer {
  return {
    subject: item(raw?.subject),
    mode: raw?.mode ?? mode,
    approximate: raw?.approximate,
    shelf: shelfFromServer(raw?.shelf),
    notes: raw?.notes ?? [],
  };
}

export function mapFromServer(raw: MapSummary | null | undefined): MapSummary {
  return {
    by: raw?.by ?? "point",
    point: raw?.point,
    zoom: raw?.zoom,
    tiles: (raw?.tiles ?? []).map((t) => ({ ...t, blocks: t.blocks ?? 0, health: t.health ?? {} })),
    blocks: raw?.blocks ?? 0,
    unavailable: raw?.unavailable ?? [],
    notes: raw?.notes ?? [],
  };
}

export function explainFromServer(raw: ExplainAnswer | null | undefined): ExplainAnswer {
  return {
    ...(raw ?? { resolves_through: "", point: "" }),
    subject: item(raw?.subject),
    resolves_through: raw?.resolves_through ?? "",
    point: raw?.point ?? "",
    aspects: (raw?.aspects ?? []).map((a) => ({ ...a, layers: a.layers ?? [] })),
    notes: raw?.notes ?? [],
  };
}

export function decisionFromServer(
  raw: DecisionContextAnswer | null | undefined,
): DecisionContextAnswer {
  return {
    ...(raw as DecisionContextAnswer),
    subject: item(raw?.subject),
    decision: raw?.decision ?? { document: "", unit: "", variant: "", at: "" },
    check: raw?.check ?? "unavailable",
    changes: raw?.changes ?? [],
    changes_total: raw?.changes_total ?? 0,
    since: raw?.since ?? [],
    since_total: raw?.since_total ?? 0,
    notes: raw?.notes ?? [],
  };
}
