import React, { useLayoutEffect, useRef, useState } from "react";
import { useCurrentFrame, useVideoConfig } from "remotion";
import type { TimelineEvent } from "../../types.ts";
import { revealAt, type Entry } from "../terminal-reveal.ts";
import { theme } from "./theme.ts";
import { TERM_FS, TERM_LH, TERM_PAD_X, TERM_TEXT_WIDTH } from "./layout.ts";
import { LineMark, lineMatches } from "./Marks.tsx";

interface Props {
  events: TimelineEvent[];
  /** Events revealed at the scene's first and last frame (see SceneTiming). */
  revealStart: number;
  revealEnd: number;
  /** When the scene's commands and answers are typed, for a scene that types them on spoken words. */
  typing?: Entry[];
  /** Output lines containing one of these are marked as they appear. */
  highlight?: string[];
  /** The lines the window scrolls to: this scene's marks and those of its neighbours over the same output. */
  anchors?: string[];
}

/** The window's padding above and below the transcript. */
const PAD_TOP = 30;
const PAD_BOTTOM = 22;

const mono = (extra: React.CSSProperties = {}): React.CSSProperties => ({
  fontFamily: theme.fontMono,
  fontSize: TERM_FS,
  lineHeight: TERM_LH,
  // The characters as they are typed: no ligature joins "</" or "--".
  fontVariantLigatures: "none",
  ...extra,
});

const Prompt: React.FC = () => <span style={mono({ color: theme.termGreen, flex: "none", fontWeight: 600 })}>$</span>;

const Cursor: React.FC<{ on: boolean }> = ({ on }) => (
  <span style={{ display: "inline-block", width: 14, height: TERM_FS, marginLeft: 4, translate: "0px 5px", background: theme.termText, opacity: on ? 0.85 : 0.12, borderRadius: 2 }} />
);

/** What an output block is drawn with. */
interface OutputProps {
  /** Lines with one of these are marked, and lines with one of `anchors` are scrolled to. */
  highlight?: string[];
  anchors?: string[];
  /** The frame of the scene at which the output appeared. */
  from?: number;
  /** The cursor at the end of a question that waits for its answer. */
  cursor?: React.ReactNode;
}

/** An output block, one element per line so a single line can carry a mark. */
const OutputLines: React.FC<OutputProps & { text: string; isError: boolean }> = ({ text, isError, highlight, anchors, from, cursor }) => (
  <div style={mono({ color: isError ? theme.termRed : theme.termText, opacity: isError ? 1 : 0.92, whiteSpace: "pre-wrap", wordBreak: "break-word" })}>
    {text.split("\n").map((line, i, lines) => {
      const on = lineMatches(line, highlight);
      return (
        <div key={i} data-hl={lineMatches(line, anchors) ? "" : undefined}>
          <LineMark on={on} width={TERM_TEXT_WIDTH} from={from}>
            {line || "\u00a0"}
            {i === lines.length - 1 ? cursor : null}
          </LineMark>
        </div>
      );
    })}
  </div>
);

/** A completed (already-revealed) event: `$ command`, a `# comment`, or output. */
function renderBlock(ev: TimelineEvent, output: OutputProps): React.ReactNode {
  switch (ev.kind) {
    case "comment":
      return <div style={mono({ color: theme.termDim, whiteSpace: "pre-wrap", wordBreak: "break-word" })}># {ev.text}</div>;
    case "command":
      return (
        <div style={{ display: "flex", gap: 14 }}>
          <Prompt />
          <div style={mono({ color: theme.termText, flex: 1, whiteSpace: "pre-wrap", wordBreak: "break-word" })}>{ev.text}</div>
        </div>
      );
    case "output":
      if (!ev.text) return null;
      return <OutputLines text={ev.text} isError={ev.isError} {...output} />;
    default:
      return null;
  }
}

/**
 * A plain shell session replay, without any Claude chrome. Events reveal
 * progressively between the scene's two anchors (revealStart to revealEnd):
 * the line being typed (a command or comment) carries the blinking cursor,
 * as does a question that waits for its answer, and a bare `$ ▌` waiting
 * prompt is shown only between commands. The session starts at the top of the
 * window and stays on its bottom edge once it is longer than the window.
 */
export const PlainTerminal: React.FC<Props> = ({ events, revealStart, revealEnd, typing: typedAt, highlight, anchors = highlight }) => {
  const localFrame = useCurrentFrame();
  const { durationInFrames } = useVideoConfig();
  const blinkOn = localFrame % 30 < 16;
  const now = revealAt(localFrame, durationInFrames, { revealStart, revealEnd }, events, typedAt);
  const frac = now.typed;

  const waiting = now.waiting;
  const shown = events
    .slice(now.first, now.done)
    .map((ev, k) => (waiting && ev.kind === "output" && now.first + k === waiting.event ? { ...ev, text: ev.text.slice(0, waiting.upTo) } : ev));
  const inProgress = now.current === undefined ? undefined : events[now.current];
  // Narrow to the typeable variants so `.text` is available (tool_use has none).
  const typing = inProgress && (inProgress.kind === "command" || inProgress.kind === "comment") ? inProgress : null;
  const typed = typing ? typing.text.slice(0, Math.max(1, Math.ceil(frac * typing.text.length))) : "";

  /** The frame of the scene at which the output at this index appeared. */
  const appearedAt = (index: number) => typedAt?.filter((e) => e.answer === undefined && e.event < index).at(-1)?.output ?? 0;

  // A transcript longer than the window sits on its bottom edge, as in a
  // terminal, so an output taller than the window loses its top. When a line
  // to scroll to is in the last output and above the window, scroll the
  // transcript down until the line sits a few rows below the top edge.
  const boxRef = useRef<HTMLDivElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const [shift, setShift] = useState(0);
  // The newest output on screen: one revealing now, or the last one shown.
  const newest = inProgress?.kind === "output" ? inProgress : !inProgress ? shown[shown.length - 1] : undefined;
  useLayoutEffect(() => {
    const box = boxRef.current;
    const body = bodyRef.current;
    let next = 0;
    if (box && body && newest?.kind === "output") {
      const hl = body.querySelector<HTMLElement>(`[data-ev="${newest.i}"] [data-hl]`);
      if (hl) {
        let y = 0;
        for (let el: HTMLElement | null = hl; el && el !== body; el = el.offsetParent as HTMLElement | null) y += el.offsetTop;
        const bodyTop = box.clientHeight - PAD_BOTTOM - body.offsetHeight;
        const hlTop = bodyTop + y;
        if (hlTop < PAD_TOP) next = Math.min(PAD_TOP + 4 * TERM_FS * TERM_LH - hlTop, PAD_TOP - bodyTop);
      }
    }
    if (next !== shift) setShift(next);
  });

  return (
    <div
      style={{
        position: "absolute",
        inset: 0,
        display: "flex",
        flexDirection: "column",
        justifyContent: "flex-end",
        overflow: "hidden",
        padding: `${PAD_TOP}px ${TERM_PAD_X}px ${PAD_BOTTOM}px`,
        background: theme.termBg,
      }}
      ref={boxRef}
    >
      <div ref={bodyRef} style={{ position: "relative", marginBottom: "auto", display: "flex", flexDirection: "column", gap: 12, transform: `translateY(${shift}px)` }}>
      {shown.map((ev, k) => (
        <div key={ev.i} data-ev={ev.i}>
          {renderBlock(ev, {
            highlight,
            anchors,
            from: appearedAt(now.first + k),
            cursor: now.first + k === waiting?.event ? <Cursor on={blinkOn} /> : null,
          })}
        </div>
      ))}

      {/* Output reveals fully as it comes into range; commands/comments type in below. */}
      {inProgress && !typing ? <div key={`ip-${inProgress.i}`} data-ev={inProgress.i}>{renderBlock(inProgress, { highlight, anchors })}</div> : null}

      {typing?.kind === "comment" ? (
        <div style={mono({ color: theme.termDim, whiteSpace: "pre-wrap", wordBreak: "break-word" })}>
          # {typed}
          <Cursor on={blinkOn} />
        </div>
      ) : typing?.kind === "command" ? (
        <div style={{ display: "flex", gap: 14 }}>
          <Prompt />
          <div style={mono({ color: theme.termText, flex: 1, whiteSpace: "pre-wrap", wordBreak: "break-word" })}>
            {typed}
            <Cursor on={blinkOn} />
          </div>
        </div>
      ) : waiting ? null : (
        // Between commands (or finished): a single waiting prompt with the cursor.
        <div style={{ display: "flex", gap: 14 }}>
          <Prompt />
          <Cursor on={blinkOn} />
        </div>
      )}
      </div>
    </div>
  );
};
