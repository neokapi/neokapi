/**
 * How much of a shell session is on screen at a frame of a scene, as
 * arithmetic the composition and the tests share.
 */
import type { CaptionsFile, TimelineEvent } from "../types.ts";
import { cueWord } from "../lib/cue-word.ts";

/** Characters a second at which a command is typed onto the screen. */
const TYPING_CPS = 20;
/** The slowest a command is typed while the narration speaks it, in characters a second. */
const SPOKEN_TYPING_CPS = 6;
/** The shortest a command is typed over, in seconds. */
const TYPING_MIN_SEC = 0.2;
/** Seconds between the end of a command and its output. */
const ENTER_SEC = 0.25;

/** One thing a person types in a scene: a command, or the answer to a question. */
export interface Entry {
  /** Index of the command, or of the output that asks the question. */
  event: number;
  /** For an answer: which of the output's questions it answers, from 0. */
  answer?: number;
  /** The frames of the scene over which it is typed, and the frame the text after it appears. */
  from: number;
  to: number;
  output: number;
}

/** A scene's share of the session: the event counts at its first and last frame. */
export interface RevealSpan {
  revealStart: number;
  revealEnd: number;
}

/** What a scene has a person type, in order: each command, and each answer it asks for. */
function entriesOf(span: RevealSpan, events: TimelineEvent[]): Array<Pick<Entry, "event" | "answer">> {
  const out: Array<Pick<Entry, "event" | "answer">> = [];
  const end = Math.min(events.length, Math.floor(span.revealEnd));
  for (let i = Math.round(span.revealStart); i < end; i++) {
    const ev = events[i]!;
    if (ev.kind === "command") out.push({ event: i });
    if (ev.kind === "output") ev.questions?.forEach((_, answer) => out.push({ event: i, answer }));
  }
  return out;
}

/**
 * When a scene types its commands and answers: each one ends as its `enter`
 * word does. A command whose first word is spoken before that is typed along
 * with the words, and any other command just before it is entered. Undefined when the scene has no such words, or when a word has no
 * time in the captions, as in a language the words were not written for.
 */
export function typingOf(
  scene: { id: string; enter?: string | string[] },
  span: RevealSpan,
  events: TimelineEvent[],
  captions: CaptionsFile | null,
  fps: number,
): Entry[] | undefined {
  const words = scene.enter === undefined ? [] : [scene.enter].flat();
  const spoken = captions?.scenes.find((s) => s.id === scene.id)?.captions;
  if (words.length === 0 || !spoken) return undefined;
  const all = entriesOf(span, events);
  // A scene with a word for each command alone shows the answers with the output.
  const typed = words.length < all.length ? all.filter((e) => e.answer === undefined) : all;
  if (typed.length !== words.length) return undefined;

  const out: Entry[] = [];
  let at = 0;
  let free = 0;
  for (const [i, word] of words.entries()) {
    const { event, answer } = typed[i]!;
    const ev = events[event]!;
    const command = answer === undefined && ev.kind === "command" ? ev.text : "";
    const length = command.length;
    const want = cueWord(word);
    const first = cueWord(command.split(/\s+/)[0] ?? "");
    let named: number | undefined;
    for (; at < spoken.length && cueWord(spoken[at]!.text) !== want; at++) {
      if (named === undefined && first && cueWord(spoken[at]!.text) === first) named = spoken[at]!.startMs;
    }
    if (at >= spoken.length) return undefined;
    const end = Math.round((spoken[at++]!.endMs / 1000) * fps);
    const fast = end - Math.round((length / TYPING_CPS) * fps);
    const along = named === undefined ? fast : Math.max(Math.round((named / 1000) * fps), end - Math.round((length / SPOKEN_TYPING_CPS) * fps));
    const from = Math.max(free, Math.min(fast, along));
    const to = Math.max(end, from + (length ? Math.round(TYPING_MIN_SEC * fps) : 0));
    free = to + Math.round(ENTER_SEC * fps);
    out.push({ event, ...(answer === undefined ? {} : { answer }), from, to, output: free });
  }
  return out;
}

export interface Reveal {
  /** Index of the first event on screen: the last command that cleared the window. */
  first: number;
  /** Events on screen (exclusive end). */
  done: number;
  /** The event being typed or printed, if there is one. */
  current?: number;
  /** How much of the command or comment at `current` is typed, 0 to 1. */
  typed: number;
  /** The output that waits for an answer, and how much of its text is on screen. */
  waiting?: { event: number; upTo: number };
}

/** The end (exclusive) of a command together with its output. */
function endOfCommand(events: TimelineEvent[], command: number): number {
  let end = command + 1;
  while (events[end]?.kind === "output") end++;
  return end;
}

/** What is on screen at `frame` of a scene of `frames` frames. */
export function revealAt(frame: number, frames: number, span: RevealSpan, events: TimelineEvent[], typing?: Entry[]): Reveal {
  const { revealStart, revealEnd } = span;
  const end = Math.min(events.length, revealEnd);
  const now: Reveal = { first: 0, done: 0, typed: 0 };
  // The last event whose command may have cleared the window.
  let upTo: number;
  if (typing?.length) {
    now.done = Math.round(revealStart);
    const question = (event: number, answer: number): Reveal["waiting"] => {
      const ev = events[event];
      const at = ev?.kind === "output" ? ev.questions?.[answer] : undefined;
      return at !== undefined && typing.some((e) => e.event === event && e.answer === answer) ? { event, upTo: at } : undefined;
    };
    for (const e of typing) {
      if (e.answer !== undefined) {
        if (frame < e.to) break;
        now.waiting = question(e.event, e.answer + 1);
        continue;
      }
      if (frame < e.output) {
        const p = Math.max(0, Math.min(1, (frame - e.from) / Math.max(1, e.to - e.from)));
        if (p > 0) [now.current, now.typed] = [e.event, p];
        break;
      }
      now.done = endOfCommand(events, e.event);
      now.waiting = question(e.event + 1, 0);
    }
    // The scene's first command has the window to itself from the scene's start.
    upTo = frame < typing[0]!.output ? typing[0]!.event : (now.current ?? now.done - 1);
  } else {
    const p = frames > 0 ? Math.min(1, frame / frames) : 1;
    const exact = Math.min(end, revealStart + (revealEnd - revealStart) * p);
    now.done = Math.floor(exact);
    if (now.done < end) [now.current, now.typed] = [now.done, exact - now.done];
    upTo = now.current ?? now.done - 1;
  }
  for (let i = 0; i <= upTo; i++) {
    const ev = events[i];
    if (ev?.kind === "command" && ev.clear) now.first = i;
  }
  return now;
}

/**
 * The lines the window scrolls to in each terminal scene: the marked lines of
 * all neighbouring scenes over the same output, so the view stays where it is
 * while the marks move from line to line.
 */
export function scrollAnchors(scenes: Array<{ kind: string; marks: string[] }>, spans: RevealSpan[]): string[][] {
  const same = (a: number, b: number) =>
    scenes[b]?.kind === "terminal" && Math.floor(spans[a]!.revealEnd) === Math.floor(spans[b]!.revealEnd);
  return scenes.map((s, i) => {
    if (s.kind !== "terminal") return [];
    let from = i;
    let to = i;
    while (from > 0 && same(i, from - 1)) from--;
    while (to + 1 < scenes.length && same(i, to + 1)) to++;
    return scenes.slice(from, to + 1).flatMap((x) => x.marks);
  });
}
