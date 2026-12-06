import React from "react";
import type { StageRole } from "./PipelineDiagram";
import "./diagram.css";

/*
  ReuseLadderDiagram: a top-to-bottom cascade of tests. Each rung asks one
  question of a block; a block that passes takes the rung's outcome on the
  right, and a block that fails falls to the next rung. The last node is where
  every block that passed no rung ends up.

      <ReuseLadderDiagram
        rungs={[
          { label: "exact match", sub: "plain, structural, general key", outcome: "fill the target" },
          { label: "cosmetic edit", sub: "same words", outcome: "fill the target" },
          { label: "prior version", sub: "governance unchanged", outcome: "reference to the AI" },
        ]}
        fallthrough={{ label: "fresh draft" }}
      />

  Pure SVG + CSS: light/dark with no JS, SSR-safe.
*/

export interface ReuseRung {
  /** The test this rung applies. */
  label: string;
  /** Optional one-line detail under the label. */
  sub?: string;
  /** What a block that passes the test receives. */
  outcome: string;
  /** Optional detail under the outcome. */
  outcomeSub?: string;
  role?: StageRole;
}

export interface ReuseLadderDiagramProps {
  rungs: ReuseRung[];
  /** Where a block that passed no rung goes. */
  fallthrough: { label: string; sub?: string };
  /** Label on each downward edge (default "no"). */
  missLabel?: string;
  /** Label on each rightward edge (default "yes"). */
  hitLabel?: string;
  caption?: string;
}

const NODE_H = 44;
const V_GAP = 34;
const TOP = 10;
const LEFT = 12;
const H_GAP = 70;
const CHAR = 6.6;

const roleBox = (role?: StageRole) => (role && role !== "tool" ? ` kdx-box--${role}` : "");

export function ReuseLadderDiagram({
  rungs,
  fallthrough,
  missLabel = "no",
  hitLabel = "yes",
  caption,
}: ReuseLadderDiagramProps): React.ReactElement {
  const widthOf = (a: string, b?: string) => Math.max(a.length * CHAR, (b ?? "").length * 5.4) + 28;
  const testW = Math.max(
    150,
    ...rungs.map((r) => widthOf(r.label, r.sub)),
    widthOf(fallthrough.label, fallthrough.sub),
  );
  const outW = Math.max(130, ...rungs.map((r) => widthOf(r.outcome, r.outcomeSub)));
  const outX = LEFT + testW + H_GAP;
  const totalW = outX + outW + LEFT;
  const rowY = (i: number) => TOP + i * (NODE_H + V_GAP);
  const totalH = rowY(rungs.length) + NODE_H + (caption ? 6 : 12);
  const cx = LEFT + testW / 2;

  return (
    <div className="kdx">
      <div className="kdx-scroll">
        <div className="kdx-canvas" style={{ minWidth: Math.min(totalW, 420), maxWidth: totalW }}>
          <svg
            viewBox={`0 0 ${totalW} ${totalH}`}
            xmlns="http://www.w3.org/2000/svg"
            role="img"
            aria-label={`Tests in order: ${rungs.map((r) => `${r.label} gives ${r.outcome}`).join(", then ")}, else ${fallthrough.label}`}
          >
            <defs>
              <marker
                id="kdx-rl-d"
                markerWidth="8"
                markerHeight="8"
                refX="3"
                refY="5.5"
                orient="auto"
              >
                <path d="M0,0 L6,0 L3,6 Z" className="kdx-arrow" />
              </marker>
              <marker
                id="kdx-rl-r"
                markerWidth="8"
                markerHeight="8"
                refX="5"
                refY="3"
                orient="auto"
              >
                <path d="M0,0 L6,3 L0,6 Z" className="kdx-arrow" />
              </marker>
            </defs>

            {rungs.map((r, i) => {
              const y = rowY(i);
              const midY = y + NODE_H / 2;
              const next = rowY(i + 1);
              return (
                <g key={`${r.label}-${i}`}>
                  <Box x={LEFT} y={y} w={testW} label={r.label} sub={r.sub} role={r.role} />
                  <line
                    x1={LEFT + testW}
                    y1={midY}
                    x2={outX - 2}
                    y2={midY}
                    className="kdx-channel"
                    markerEnd="url(#kdx-rl-r)"
                  />
                  <text
                    x={LEFT + testW + H_GAP / 2}
                    y={midY - 5}
                    textAnchor="middle"
                    fontSize={9}
                    className="kdx-note"
                  >
                    {hitLabel}
                  </text>
                  <Box
                    x={outX}
                    y={y}
                    w={outW}
                    label={r.outcome}
                    sub={r.outcomeSub}
                    role="translate"
                  />
                  <line
                    x1={cx}
                    y1={y + NODE_H}
                    x2={cx}
                    y2={next - 2}
                    className="kdx-channel"
                    markerEnd="url(#kdx-rl-d)"
                  />
                  <text
                    x={cx + 8}
                    y={(y + NODE_H + next) / 2 + 3}
                    fontSize={9}
                    className="kdx-note"
                  >
                    {missLabel}
                  </text>
                </g>
              );
            })}

            <Box
              x={LEFT}
              y={rowY(rungs.length)}
              w={testW}
              label={fallthrough.label}
              sub={fallthrough.sub}
              role="io"
            />
          </svg>
        </div>
      </div>
      {caption && <p className="kdx-caption">{caption}</p>}
    </div>
  );
}

function Box({
  x,
  y,
  w,
  label,
  sub,
  role,
}: {
  x: number;
  y: number;
  w: number;
  label: string;
  sub?: string;
  role?: StageRole;
}): React.ReactElement {
  const c = x + w / 2;
  return (
    <g>
      <rect x={x} y={y} width={w} height={NODE_H} rx={9} className={`kdx-box${roleBox(role)}`} />
      <text x={c} y={sub ? y + 19 : y + 26} textAnchor="middle" fontSize={12} className="kdx-label">
        {label}
      </text>
      {sub && (
        <text x={c} y={y + 33} textAnchor="middle" fontSize={9} className="kdx-sub">
          {sub}
        </text>
      )}
    </g>
  );
}

export default ReuseLadderDiagram;
