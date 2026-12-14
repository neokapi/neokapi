import React, { useMemo } from "react";
import { cn } from "../../lib/utils";
import { DirectionalText } from "../../lib/text-direction";
import { boxPercent, extentOf, flattenGeometry, topUnits, type PlacedBlock } from "./geometry";
import { blockSideText } from "./renderDoc";
import { roleStyle } from "./roleStyle";
import type { ContentTree } from "./types";
import { t } from "@neokapi/i18n-react/runtime";

// LayoutView — the editor's spatial layout view (WS5). For layout-aware sources
// (PDF, Docling/DocLang, slide/sheet coordinates) it places each block's
// bounding box on a scaled page, colored by role and numbered by reading order,
// so the document's physical structure is legible — the spatial counterpart to
// the reflowable StructureView. It is a pure projection of the ContentTree's
// `geometry` field; blocks without geometry are listed separately as unplaced.

export interface LayoutViewProps {
  tree: ContentTree;
  /** "source" or a target variant key — selects which text the boxes show. */
  side?: string;
  className?: string;
}

interface Page {
  page: number;
  blocks: PlacedBlock[];
  /** Coordinate-space extent the boxes live in (for scaling to the rendered page). */
  extentW: number;
  extentH: number;
}

function groupPages(placed: PlacedBlock[]): Page[] {
  const byPage = new Map<number, PlacedBlock[]>();
  for (const p of placed) {
    const pg = p.g.page && p.g.page > 0 ? p.g.page : 1;
    (byPage.get(pg) ?? byPage.set(pg, []).get(pg)!).push(p);
  }
  const pages: Page[] = [];
  for (const [page, blocks] of [...byPage.entries()].sort((a, b) => a[0] - b[0])) {
    // Extent: the normalized grid when a resolution is given (DocLang = 512),
    // else the max box extent (+ a small margin) so absolute-point boxes fit.
    const { extentW, extentH } = extentOf(blocks);
    pages.push({ page, blocks, extentW, extentH });
  }
  return pages;
}

function PageCanvas({
  page,
  side,
  showGlyphs,
}: {
  page: Page;
  side: string;
  showGlyphs: boolean;
}): React.ReactElement {
  const { extentW, extentH } = page;
  return (
    <figure className="m-0 flex flex-col gap-1">
      <figcaption className="text-xs text-muted-foreground">
        {t("Page {page} · {count, plural, one {# block} other {# blocks}}", {
          page: page.page,
          count: page.blocks.length,
        })}
      </figcaption>
      <div
        className="relative w-full max-w-sm overflow-hidden rounded-md border bg-muted/20 shadow-sm"
        style={{ aspectRatio: `${extentW} / ${extentH}` }}
        data-testid="layout-page"
      >
        {page.blocks.map((b) => {
          const rs = roleStyle(b.node.structure?.role ?? b.node.type, b.node.structure?.level);
          // Bottom-left origin: flip Y so the page renders top-down (shared math).
          const p = boxPercent(b.g, extentW, extentH);
          const { text: rawText, locale } = blockSideText(b.node, side);
          const text = rawText.trim();
          return (
            <div
              key={b.node.id}
              data-testid="layout-box"
              data-role={b.node.structure?.role ?? b.node.type ?? ""}
              className={cn(
                "absolute overflow-hidden rounded-[2px] border border-current/40 px-1 py-0.5 text-[9px] leading-tight",
                rs.className,
              )}
              style={{
                left: `${p.left}%`,
                top: `${p.top}%`,
                width: `${p.width}%`,
                height: `${p.height}%`,
              }}
              title={`#${b.order} ${rs.label}\n${text}\n[${Math.round(b.g.x)}, ${Math.round(
                b.g.y,
              )}, ${Math.round(b.g.w)}×${Math.round(b.g.h)}]`}
            >
              <span className="font-mono opacity-60">{b.order}</span>{" "}
              <DirectionalText locale={locale} className="align-middle">
                {text}
              </DirectionalText>
            </div>
          );
        })}
        {showGlyphs &&
          page.blocks.flatMap((b) =>
            (b.g.glyphs ?? []).map((gl, i) => (
              <div
                key={`${b.node.id}-g${i}`}
                data-testid="layout-glyph"
                className="pointer-events-none absolute rounded-[1px] border border-sky-500/70 bg-sky-400/10"
                style={{
                  left: `${(gl.x / extentW) * 100}%`,
                  top: `${(topUnits(b.g.origin, gl.y, gl.h, extentH) / extentH) * 100}%`,
                  width: `${(gl.w / extentW) * 100}%`,
                  height: `${(gl.h / extentH) * 100}%`,
                }}
                title={gl.text}
              />
            )),
          )}
      </div>
    </figure>
  );
}

export default function LayoutView({
  tree,
  side = "source",
  className,
}: LayoutViewProps): React.ReactElement {
  const { placed, unplaced } = useMemo(() => flattenGeometry(tree), [tree]);
  const pages = useMemo(() => groupPages(placed), [placed]);
  const hasGlyphs = useMemo(() => placed.some((b) => (b.g.glyphs?.length ?? 0) > 0), [placed]);
  const [showGlyphs, setShowGlyphs] = React.useState(false);

  if (placed.length === 0) {
    return (
      <p className="py-3 text-sm text-muted-foreground">
        No page geometry in this document. The layout view applies to layout-aware sources (PDF,
        Docling/DocLang, slides). Use the Structure tab for the reflowable outline.
      </p>
    );
  }

  return (
    <div className={cn("flex flex-col gap-4", className)}>
      {hasGlyphs && (
        <label className="flex w-fit items-center gap-2 text-xs text-muted-foreground">
          <input
            type="checkbox"
            checked={showGlyphs}
            onChange={(e) => setShowGlyphs(e.target.checked)}
          />
          Per-glyph geometry (show character boxes)
        </label>
      )}
      <div className="flex flex-wrap gap-4">
        {pages.map((p) => (
          <PageCanvas key={p.page} page={p} side={side} showGlyphs={showGlyphs} />
        ))}
      </div>
      {unplaced.length > 0 && (
        <p className="text-xs text-muted-foreground">
          {t(
            "{count, plural, one {# block without geometry (not shown on a page).} other {# blocks without geometry (not shown on a page).}}",
            { count: unplaced.length },
          )}
        </p>
      )}
    </div>
  );
}
