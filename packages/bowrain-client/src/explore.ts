/**
 * The navigation answers over a project's context graph (the context retrieval AD), as the
 * server's `GET /:ws/:id/context/*` routes return them. The shapes are the
 * ones `@neokapi/context-explorer` declares for every venue, so a client draws
 * the same document `kapi context <verb> --json` prints.
 *
 * The readers here fill every list the server may leave out. A Go handler
 * writes a nil slice as `null`, and a client that persists its cache may hold
 * an answer from an older server; both read as an empty list.
 */

import type {
  AxisFilter,
  BlockContent,
  ContentText,
  DecisionContextAnswer,
  ExplainAnswer,
  FeedTouched,
  ImpactAnswer,
  LensQuery,
  LensSummary,
  MapSummary,
  NavItem,
  NeighboursAnswer,
  Shelf,
  SimilarAnswer,
  SimilarMode,
} from "@neokapi/context-explorer/types.ts";
import type { PinnedCollection, PinnedReview } from "@neokapi/context-explorer/pinned.ts";

export type {
  AxisFilter,
  MapAxis,
  MapAxisKind,
  MapSlice,
  TilePlace,
  BlockContent,
  BlockLimit,
  ContentText,
  FeedTouched,
  FeedTouchedItem,
  ImpactAnswer,
  Lens,
  LensGroup,
  LensQuery,
  LensShade,
  LensSummary,
  LensTile,
  RedraftResult,
  ResolvedLimit,
  ShelfKind,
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
export type {
  PinnedCollection,
  PinnedItem,
  PinnedItemInput,
  PinnedReview,
  PinnedReviewLanguage,
  PinnedReviewScope,
} from "@neokapi/context-explorer/pinned.ts";

/** One page of a shelf, as the neighbours route pages it. */
export interface ShelfQuery {
  /** Only this relation's shelf. */
  relation?: string;
  limit?: number;
  offset?: number;
}

/**
 * How the project map is laid out: every point, one point by file or kind, or
 * a slice of the files grouped by an axis within filters.
 */
export interface MapQuery {
  /** Zoom into this point, written `profile/channel`; "" is the project default. */
  point?: string;
  by?: "document" | "kind";
  /** Slice by this axis instead: product, channel, a declared axis, or collection or file. */
  groupBy?: string;
  /** Keep the files within each filter; a geo or range value keeps the values inside it. */
  where?: AxisFilter[];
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
    empty: raw?.empty || undefined,
  };
}

// A text's runs are left out when the server sent none (a nil slice arrives
// as null), so a page draws the plain text.
function textFromServer(raw: ContentText): ContentText {
  return { ...raw, runs: raw.runs ?? undefined };
}

function contentFromServer(raw: BlockContent | null | undefined): BlockContent | undefined {
  if (!raw?.source) return undefined;
  return {
    source: textFromServer(raw.source),
    targets: (raw.targets ?? []).map(textFromServer),
    cap: raw.cap ?? 0,
    markup: raw.markup || undefined,
    unit: raw.unit || undefined,
  };
}

export function neighboursFromServer(raw: NeighboursAnswer | null | undefined): NeighboursAnswer {
  return {
    subject: item(raw?.subject),
    content: contentFromServer(raw?.content),
    limits: raw?.limits ?? undefined,
    shelves: (raw?.shelves ?? []).map(shelfFromServer),
    notes: raw?.notes ?? [],
  };
}

/** What a feed entry touched, with its items filled. */
export function touchedFromServer(raw: FeedTouched | null | undefined, entry: string): FeedTouched {
  return {
    entry: raw?.entry ?? entry,
    kind: raw?.kind ?? "",
    total: raw?.total ?? 0,
    floor: raw?.floor,
    offset: raw?.offset,
    text_cap: raw?.text_cap ?? 0,
    items: (raw?.items ?? []).map((it) => ({ ...item(it), targets: it?.targets ?? undefined })),
    notes: raw?.notes ?? [],
  };
}

/** A pinned collection's review batch with its lists filled. */
export function pinnedReviewFromServer(raw: PinnedReview): PinnedReview {
  return {
    scope: { ...raw.scope, notes: raw.scope?.notes ?? [] },
    languages: raw.languages ?? [],
  };
}

/** A pinned collection with its items filled. */
export function pinnedFromServer(raw: PinnedCollection): PinnedCollection {
  return { ...raw, items: raw.items ?? [] };
}

/** A proposed change's impact with its lists filled. */
export function impactFromServer(raw: ImpactAnswer): ImpactAnswer {
  return {
    ...raw,
    locales: raw.locales ?? [],
    scopes: (raw.scopes ?? []).map((s) => ({ ...s, locales: s.locales ?? [] })),
    unavailable: raw.unavailable ?? [],
    notes: raw.notes ?? [],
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
    group_by: raw?.group_by || undefined,
    axis: raw?.axis ?? undefined,
    where: raw?.where ?? undefined,
    axes: raw?.axes ?? undefined,
    files: raw?.files,
  };
}

/** Reads a lens answer, filling every list the server may leave out. */
export function lensFromServer(
  raw: LensSummary | null | undefined,
  lens: LensQuery["lens"],
): LensSummary {
  return {
    lens: raw?.lens ?? lens,
    size:
      raw?.size ?? (lens === "people" ? "decisions" : lens === "time" ? "operations" : "blocks"),
    group_by: raw?.group_by || undefined,
    groups: raw?.groups ?? undefined,
    where: raw?.where ?? [],
    period: raw?.period ?? undefined,
    tiles: (raw?.tiles ?? []).map((t) => ({ ...t, size: t.size ?? 0, shade: t.shade ?? {} })),
    total: raw?.total ?? 0,
    files: raw?.files ?? 0,
    filtered: raw?.filtered ?? false,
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
