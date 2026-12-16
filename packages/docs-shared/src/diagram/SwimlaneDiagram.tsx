import React from "react";
import type { StageRole } from "./PipelineDiagram";
import { useArrowMarker } from "./useArrowMarker";
import "./diagram.css";

// Messages appear in order down the diagram. An arrow connects two actors. A note
// beside a lifeline records work by that actor alone.

export interface SwimlaneActor {
  label: string;
  /** Mono sub-line under the actor header (e.g. "web / desktop"). */
  sub?: string;
  role?: StageRole;
}

export interface SwimlaneMessage {
  /** Index of the source actor. */
  from: number;
  /** Index of the target actor. `from === to` renders a self-note. */
  to: number;
  /** Message text shown on (or beside) the arrow. */
  label: string;
  /** Optional second line of message text. */
  detail?: string;
}

export interface SwimlaneDiagramProps {
  actors: SwimlaneActor[];
  messages: SwimlaneMessage[];
  caption?: string;
}

const PAD = 16;
const HEADER_H = 40; // actor header band
const TOP = PAD + HEADER_H + 24; // first message baseline
const ROW_H = 38; // vertical step per message
const CHAR = 7.2;
const MIN_COL = 150;

const roleBox = (role?: StageRole) => (role && role !== "tool" ? ` kdx-box--${role}` : "");
const roleSub = (role?: StageRole) => (role && role !== "tool" ? ` kdx-sub--${role}` : "");

const actorWidth = (a: SwimlaneActor): number =>
  Math.max(MIN_COL, Math.round(Math.max(a.label.length, (a.sub ?? "").length) * CHAR) + 28);

const LINE_H = 12;
const detailLines = (detail?: string): string[] => {
  if (!detail) return [];
  if (detail.length <= 36) return [detail];
  const lines: string[] = [];
  for (const word of detail.split(/\s+/)) {
    const tail = lines.at(-1);
    if (tail && tail.length + word.length < 36) lines[lines.length - 1] += ` ${word}`;
    else lines.push(word);
  }
  return lines;
};

interface PlacedActor extends SwimlaneActor {
  /** Lifeline x (column center). */
  cx: number;
}

export function SwimlaneDiagram({
  actors,
  messages,
  caption,
}: SwimlaneDiagramProps): React.ReactElement {
  const marker = useArrowMarker();
  // Reserve space between lifelines for labels. The final actor writes inward.
  const last = actors.length - 1;
  const gap = actors.map(() => 0);
  let baseline = TOP;
  const rows = messages.map((m) => {
    const lines = detailLines(m.detail);
    const y = baseline;
    baseline += ROW_H + Math.max(0, lines.length - 1) * LINE_H;
    const inward = m.from === m.to && m.from === last && last > 0;
    if (Math.abs(m.from - m.to) <= 1) {
      const i = inward ? last - 1 : Math.min(m.from, m.to);
      const chars = Math.max(m.label.length, ...lines.map((line) => line.length));
      gap[i] = Math.max(gap[i], chars * 6 + 24);
    }
    return { ...m, lines, y, inward };
  });

  const placed: PlacedActor[] = [];
  let x = PAD;
  actors.forEach((a, i) => {
    const w = actorWidth(a);
    const cx = Math.max(x + w / 2, i > 0 ? placed[i - 1].cx + gap[i - 1] : 0);
    placed.push({ ...a, cx });
    x = cx + w / 2;
  });
  const totalW = PAD + (last === 0 ? Math.max(x, placed[0].cx + gap[0]) : x);

  const lifelineBottom = Math.max(TOP, baseline - ROW_H) + 18;
  const totalH = lifelineBottom + (caption ? 6 : 14);

  return (
    <div className="kdx">
      <div className="kdx-scroll">
        <div className="kdx-canvas" style={{ minWidth: Math.min(totalW, 520), maxWidth: totalW }}>
          <svg
            viewBox={`0 0 ${totalW} ${totalH}`}
            xmlns="http://www.w3.org/2000/svg"
            role="img"
            aria-label={`Sequence across ${actors.map((a) => a.label).join(", ")}`}
          >
            {marker.defs}

            {/* actor headers + lifelines */}
            {placed.map((a, i) => {
              const w = actorWidth(a);
              const hx = a.cx - w / 2 + 6;
              const hw = w - 12;
              return (
                <g key={`actor-${i}`}>
                  <rect
                    x={hx}
                    y={PAD}
                    width={hw}
                    height={HEADER_H}
                    rx={9}
                    className={`kdx-box${roleBox(a.role)}`}
                  />
                  <text
                    x={a.cx}
                    y={a.sub ? PAD + 18 : PAD + 25}
                    textAnchor="middle"
                    fontSize={12}
                    className="kdx-label"
                  >
                    {a.label}
                  </text>
                  {a.sub && (
                    <text
                      x={a.cx}
                      y={PAD + 31}
                      textAnchor="middle"
                      fontSize={9}
                      className={`kdx-sub${roleSub(a.role)}`}
                    >
                      {a.sub}
                    </text>
                  )}
                  <line
                    x1={a.cx}
                    y1={PAD + HEADER_H}
                    x2={a.cx}
                    y2={lifelineBottom}
                    className="kdx-channel"
                    opacity={0.55}
                  />
                </g>
              );
            })}

            {/* messages */}
            {rows.map(({ from, to, y, label, lines, inward }, i) => {
              const a = placed[Math.min(from, last)];
              const b = placed[Math.min(to, last)];
              const self = from === to;
              const offset = b.cx > a.cx ? 3 : -3;
              const textX = self ? a.cx + (inward ? -12 : 12) : (a.cx + b.cx) / 2;
              return (
                <g key={`msg-${i}`} textAnchor={self ? (inward ? "end" : "start") : "middle"}>
                  {self ? (
                    <circle cx={a.cx} cy={y} r={2.6} className="kdx-node kdx-node--io" />
                  ) : (
                    <line
                      x1={a.cx + offset}
                      y1={y}
                      x2={b.cx - offset}
                      y2={y}
                      className="kdx-channel"
                      markerEnd={marker.url}
                    />
                  )}
                  <text
                    x={textX}
                    y={y - (self ? 3 : 5)}
                    fontSize={9.5}
                    className={self ? "kdx-note" : "kdx-chan"}
                  >
                    {label}
                  </text>
                  {lines.map((line, j) => (
                    <text
                      key={j}
                      x={textX}
                      y={y + (self ? 9 : 11) + j * LINE_H}
                      fontSize={9}
                      className={self ? "kdx-chan" : "kdx-note"}
                    >
                      {line}
                    </text>
                  ))}
                </g>
              );
            })}
          </svg>
        </div>
      </div>
      {caption && <p className="kdx-caption">{caption}</p>}
    </div>
  );
}

export default SwimlaneDiagram;
