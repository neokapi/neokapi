import React from "react";
import "./diagram.css";

/*
  RelationGraphDiagram: a small graph of things and the typed relations
  between them. Each node sits in a grid cell (`col`, `row`; a fractional row
  centres a node between two others) and names what it is and, on a mono
  sub-line, where it is held. Each edge is a straight labelled arrow from one
  node to another. An accent node and a solid edge mark one subset (for
  example what a derived copy holds); a plain node and a dashed edge mark the
  rest, and the legend says which is which.

      <RelationGraphDiagram
        nodes={[
          { id: "decision", label: "decision", sub: "decision ledger", col: 0, row: 0, accent: true },
          { id: "block", label: "block", sub: "block cache", col: 1, row: 0, accent: true },
          { id: "point", label: "point", sub: "recipe", col: 2, row: 0 },
        ]}
        edges={[
          { from: "decision", to: "block", label: "approves" },
          { from: "block", to: "point", label: "sits at", dashed: true },
        ]}
        legend={{ accent: "in the graph copy", dashed: "not in the graph copy" }}
      />

  Pure SVG + CSS: light and dark with no JS, SSR-safe.
*/

export interface RelationNode {
  id: string;
  label: string;
  /** Mono sub-line under the label (e.g. the store that holds it). */
  sub?: string;
  /** Grid column, left to right. */
  col: number;
  /** Grid row, top to bottom; fractional rows centre a node between rows. */
  row: number;
  /** Drawn with an accent outline. */
  accent?: boolean;
}

export interface RelationEdge {
  from: string;
  to: string;
  label?: string;
  /** Drawn dashed. */
  dashed?: boolean;
}

export interface RelationGraphDiagramProps {
  nodes: RelationNode[];
  edges?: RelationEdge[];
  /** Legend lines for the accent outline and the dashed edge. */
  legend?: { accent?: string; dashed?: string };
  caption?: string;
}

const PAD = 16;
const BOX_H = 42;
const COL_GAP = 96; // room between columns for the edge labels
const ROW_GAP = 30;
const NAME_CHAR = 7;
const SUB_CHAR = 5.8;
const LABEL_CHAR = 5.6;
const LEGEND_H = 26;

const widthOf = (n: RelationNode) =>
  Math.round(Math.max(n.label.length * NAME_CHAR, (n.sub ?? "").length * SUB_CHAR)) + 24;

interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** The point where the line from the box centre towards (tx, ty) leaves the box. */
function exitPoint(b: Box, tx: number, ty: number): [number, number] {
  const cx = b.x + b.w / 2;
  const cy = b.y + b.h / 2;
  const dx = tx - cx;
  const dy = ty - cy;
  if (dx === 0 && dy === 0) return [cx, cy];
  const sx = dx === 0 ? Infinity : b.w / 2 / Math.abs(dx);
  const sy = dy === 0 ? Infinity : b.h / 2 / Math.abs(dy);
  const s = Math.min(sx, sy);
  return [cx + dx * s, cy + dy * s];
}

export function RelationGraphDiagram({
  nodes,
  edges = [],
  legend,
  caption,
}: RelationGraphDiagramProps): React.ReactElement {
  const cols = Math.max(...nodes.map((n) => n.col)) + 1;
  const colW = Array.from({ length: cols }, (_, c) =>
    Math.max(0, ...nodes.filter((n) => n.col === c).map(widthOf)),
  );
  const colX: number[] = [];
  let x = PAD;
  for (let c = 0; c < cols; c++) {
    colX.push(x);
    x += colW[c] + COL_GAP;
  }
  const totalW = x - COL_GAP + PAD;
  const maxRow = Math.max(...nodes.map((n) => n.row));
  const rowTop = (row: number) => PAD + row * (BOX_H + ROW_GAP);
  const contentBottom = rowTop(maxRow) + BOX_H;
  const hasLegend = !!(legend?.accent || legend?.dashed);
  const totalH = contentBottom + (hasLegend ? LEGEND_H + 10 : 0) + PAD;

  const boxes = new Map<string, Box>();
  for (const n of nodes) {
    const w = widthOf(n);
    boxes.set(n.id, {
      x: colX[n.col] + (colW[n.col] - w) / 2,
      y: rowTop(n.row),
      w,
      h: BOX_H,
    });
  }

  const label = edges
    .map((e) => {
      const a = nodes.find((n) => n.id === e.from)?.label ?? e.from;
      const b = nodes.find((n) => n.id === e.to)?.label ?? e.to;
      return e.label ? `${a} ${e.label} ${b}` : `${a} to ${b}`;
    })
    .join("; ");

  return (
    <div className="kdx">
      <div className="kdx-scroll">
        <div className="kdx-canvas" style={{ minWidth: Math.min(totalW, 520), maxWidth: totalW }}>
          <svg
            viewBox={`0 0 ${totalW} ${totalH}`}
            xmlns="http://www.w3.org/2000/svg"
            role="img"
            aria-label={`Relations: ${label}`}
          >
            <defs>
              <marker
                id="kdx-arrow-rel"
                markerWidth="7"
                markerHeight="7"
                refX="5.5"
                refY="3"
                orient="auto"
              >
                <path d="M0,0 L6,3 L0,6 Z" className="kdx-arrow" />
              </marker>
            </defs>

            {edges.map((e, i) => {
              const a = boxes.get(e.from);
              const b = boxes.get(e.to);
              if (!a || !b) return null;
              const [x1, y1] = exitPoint(a, b.x + b.w / 2, b.y + b.h / 2);
              const [x2, y2] = exitPoint(b, a.x + a.w / 2, a.y + a.h / 2);
              const mx = (x1 + x2) / 2;
              const my = (y1 + y2) / 2;
              const lw = (e.label ?? "").length * LABEL_CHAR + 12;
              return (
                <g key={`edge-${i}`}>
                  <path
                    d={`M${x1},${y1} L${x2},${y2}`}
                    className="kdx-channel"
                    style={e.dashed ? { strokeDasharray: "4 3" } : undefined}
                    markerEnd="url(#kdx-arrow-rel)"
                  />
                  {e.label && (
                    <>
                      <rect
                        x={mx - lw / 2}
                        y={my - 8}
                        width={lw}
                        height={16}
                        rx={7}
                        className="kdx-pill"
                      />
                      <text
                        x={mx}
                        y={my + 3.5}
                        textAnchor="middle"
                        fontSize={9}
                        className="kdx-chan"
                      >
                        {e.label}
                      </text>
                    </>
                  )}
                </g>
              );
            })}

            {nodes.map((n) => {
              const b = boxes.get(n.id)!;
              return (
                <g key={n.id}>
                  <rect
                    x={b.x}
                    y={b.y}
                    width={b.w}
                    height={b.h}
                    rx={8}
                    className={n.accent ? "kdx-box kdx-box--io" : "kdx-box"}
                  />
                  <text
                    x={b.x + b.w / 2}
                    y={b.y + (n.sub ? 18 : 25)}
                    textAnchor="middle"
                    fontSize={12}
                    className="kdx-label"
                  >
                    {n.label}
                  </text>
                  {n.sub && (
                    <text
                      x={b.x + b.w / 2}
                      y={b.y + 32}
                      textAnchor="middle"
                      fontSize={9.5}
                      className={n.accent ? "kdx-sub kdx-mono kdx-sub--io" : "kdx-note kdx-mono"}
                    >
                      {n.sub}
                    </text>
                  )}
                </g>
              );
            })}

            {hasLegend && (
              <g transform={`translate(${PAD}, ${contentBottom + 14})`}>
                {legend?.accent && (
                  <>
                    <rect
                      x={0}
                      y={2}
                      width={22}
                      height={14}
                      rx={4}
                      className="kdx-box kdx-box--io"
                    />
                    <text x={30} y={13} fontSize={10} className="kdx-note">
                      {legend.accent}
                    </text>
                  </>
                )}
                {legend?.dashed && (
                  <g
                    transform={`translate(${legend?.accent ? legend.accent.length * 5.6 + 56 : 0}, 0)`}
                  >
                    <line
                      x1={0}
                      y1={9}
                      x2={26}
                      y2={9}
                      className="kdx-channel"
                      style={{ strokeDasharray: "4 3" }}
                    />
                    <text x={34} y={13} fontSize={10} className="kdx-note">
                      {legend.dashed}
                    </text>
                  </g>
                )}
              </g>
            )}
          </svg>
        </div>
      </div>
      {caption && <p className="kdx-caption">{caption}</p>}
    </div>
  );
}

export default RelationGraphDiagram;
