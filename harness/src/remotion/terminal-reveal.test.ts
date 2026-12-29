import assert from "node:assert/strict";
import { test } from "node:test";
import type { CaptionsFile, TimelineEvent } from "../types.ts";
import { revealAt, scrollAnchors, typingOf, type Entry } from "./terminal-reveal.ts";

const FPS = 30;
const ASKS = "keep email? k\nkeep you? k\nKept 2.";
const events: TimelineEvent[] = [
  { i: 0, kind: "command", text: "kapi init" },
  { i: 1, kind: "output", text: "Initialized", isError: false },
  { i: 2, kind: "command", text: "kapi explain", clear: true },
  { i: 3, kind: "output", text: "6 files", isError: false },
  { i: 4, kind: "command", text: "kapi rules", clear: true },
  { i: 5, kind: "output", text: ASKS, isError: false, questions: [12, 24] },
];
/** Captions with half a second for each word. */
const captionsOf = (id: string, text: string): CaptionsFile => ({
  id: "demo",
  engine: "test",
  scenes: [
    {
      id,
      captions: text.split(" ").map((w, i) => ({ text: i ? ` ${w}` : w, startMs: i * 500, endMs: i * 500 + 500, timestampMs: null, confidence: null })),
    },
  ],
});
const second = { revealStart: 2, revealEnd: 4 };
const third = { revealStart: 4, revealEnd: 6 };
const explain = (enter: string | string[]) => typingOf({ id: "a", enter }, second, events, captionsOf("a", "Type kapi explain. Two rules."), FPS);

test("a command is typed up to the end of its spoken word, and its output follows", () => {
  const typing = explain("explain")!;
  const [e] = typing as [Entry];
  assert.equal(e.to, 45);
  assert.ok(e.from > 0 && e.from < e.to && e.output > e.to);

  const half = revealAt(Math.round((e.from + e.to) / 2), 300, second, events, typing);
  assert.deepEqual([half.done, half.current], [2, 2]);
  assert.ok(half.typed > 0.4 && half.typed < 0.6);
  const entered = revealAt(e.to, 300, second, events, typing);
  assert.deepEqual([entered.done, entered.current, entered.typed], [2, 2, 1]);
  const answered = revealAt(e.output, 300, second, events, typing);
  assert.deepEqual([answered.done, answered.current], [4, undefined]);
});

test("a command is typed along with its words, and no slower than a person types", () => {
  const typed = (text: string) => typingOf({ id: "a", enter: "page" }, { revealStart: 0, revealEnd: 1 }, [{ i: 0, kind: "command", text: "kapi check guide.md" }], captionsOf("a", text), FPS)![0]!;
  // "kapi" starts at 0.5 s, and the command is entered at the end of "page", 2.5 s later.
  assert.deepEqual([typed("Type kapi check and the page.").from, typed("Type kapi check and the page.").to], [15, 90]);
  // With more words between the two, it starts later than its first word.
  const slow = typed("Type kapi check and then also give it the page.");
  assert.equal(slow.to - slow.from, 95);
});

test("each command of a scene ends on a word of its own, and waits for the output before it", () => {
  const both = { revealStart: 0, revealEnd: 4 };
  const typing = typingOf({ id: "a", enter: ["init", "explain"] }, both, events, captionsOf("a", "init then explain"), FPS)!;
  assert.deepEqual(
    typing.map((e) => e.event),
    [0, 2],
  );
  assert.ok(typing[1]!.from >= typing[0]!.output);
  // The first command's output stays until the second command clears the window.
  const between = revealAt(typing[0]!.output, 300, both, events, typing);
  assert.deepEqual([between.first, between.done, between.current], [0, 2, undefined]);
  assert.equal(revealAt(typing[1]!.to, 300, both, events, typing).first, 2);
});

test("the answers to a command's questions appear on their words", () => {
  const typing = typingOf({ id: "a", enter: ["rules", "k", "suggestion"] }, third, events, captionsOf("a", "Type kapi rules and press k to keep a suggestion."), FPS)!;
  const at = (frame: number) => revealAt(frame, 300, third, events, typing).waiting;
  assert.deepEqual(at(typing[0]!.output), { event: 5, upTo: 12 });
  assert.deepEqual(at(typing[1]!.to), { event: 5, upTo: 24 });
  assert.equal(at(typing[2]!.to), undefined);
});

test("a scene with a word for the command alone shows the answers with the output", () => {
  const typing = typingOf({ id: "a", enter: "rules" }, third, events, captionsOf("a", "Type kapi rules."), FPS)!;
  const shown = revealAt(typing[0]!.output, 300, third, events, typing);
  assert.deepEqual([shown.done, shown.waiting], [6, undefined]);
});

test("a long command starts with the scene", () => {
  const long: TimelineEvent[] = [{ i: 0, kind: "command", text: "x".repeat(200) }];
  assert.equal(typingOf({ id: "a", enter: "explain" }, { revealStart: 0, revealEnd: 1 }, long, captionsOf("a", "Type kapi explain."), FPS)![0]!.from, 0);
});

test("a scene without its word, or without a command, is not typed on a word", () => {
  assert.equal(typingOf({ id: "a" }, second, events, captionsOf("a", "Type kapi explain."), FPS), undefined);
  assert.equal(explain("init"), undefined);
  assert.equal(typingOf({ id: "a", enter: "explain" }, second, events, null, FPS), undefined);
  assert.equal(typingOf({ id: "a", enter: "explain" }, { revealStart: 4, revealEnd: 4 }, events, captionsOf("a", "explain"), FPS), undefined);
});

test("a command that clears the window is alone with its output", () => {
  const typing = explain("explain");
  for (const frame of [0, 30, 60, 299]) assert.equal(revealAt(frame, 300, second, events, typing).first, 2, `frame ${frame}`);
});

test("the scene before keeps its own output to its last frame", () => {
  const first = { revealStart: 0, revealEnd: 2 };
  const typing = typingOf({ id: "a", enter: "init" }, first, events, captionsOf("a", "Type init"), FPS);
  for (const frame of [0, 60, 299]) assert.equal(revealAt(frame, 300, first, events, typing).first, 0, `frame ${frame}`);
  assert.equal(revealAt(299, 300, first, events).first, 0);
});

test("a scene that reveals nothing new leaves the next command untyped", () => {
  const still = revealAt(100, 300, { revealStart: 2, revealEnd: 2 }, events);
  assert.deepEqual([still.first, still.done, still.current], [0, 2, undefined]);
});

test("without a word the events are revealed evenly over the scene", () => {
  const half = revealAt(75, 300, { revealStart: 0, revealEnd: 2 }, events);
  assert.deepEqual([half.done, half.current, half.typed], [0, 0, 0.5]);
  assert.equal(revealAt(225, 300, { revealStart: 0, revealEnd: 2 }, events).current, 1);
});

test("neighbouring scenes over the same output scroll to the same lines", () => {
  const scenes = [
    { kind: "title", marks: [] },
    { kind: "terminal", marks: ["a"] },
    { kind: "terminal", marks: ["b"] },
    { kind: "terminal", marks: ["c"] },
  ];
  const spans = [{ revealStart: 0, revealEnd: 0 }, { revealStart: 0, revealEnd: 2 }, { revealStart: 2, revealEnd: 2 }, { revealStart: 2, revealEnd: 4 }];
  assert.deepEqual(scrollAnchors(scenes, spans), [[], ["a", "b"], ["a", "b"], ["c"]]);
});
