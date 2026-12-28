import test from "node:test";
import assert from "node:assert/strict";
import { captionsWithin, sliceCaptions, unspokenScenes, whisperLanguage, wordShareBoundaries } from "./captions.ts";

test("wordShareBoundaries splits a track by each scene's share of the words", () => {
  assert.deepEqual(wordShareBoundaries(["one two three", "four", "five six"], 6000), [0, 3000, 4000, 6000]);
});

test("sliceCaptions keeps the words that start inside a span and re-bases them", () => {
  const all = [
    { text: " a", startMs: 0, endMs: 300, timestampMs: 100, confidence: 1 },
    { text: " b", startMs: 900, endMs: 1400, timestampMs: 1000, confidence: 1 },
    { text: " c", startMs: 1500, endMs: 1900, timestampMs: 1600, confidence: 1 },
  ];
  assert.deepEqual(sliceCaptions(all, 800, 1500), [{ text: " b", startMs: 100, endMs: 600, timestampMs: 200, confidence: 1 }]);
  assert.deepEqual(
    sliceCaptions(all, 1500, 5000).map((c) => c.text),
    [" c"],
  );
});

test("captionsWithin keeps a scene's last word in its scene when the transcript times it past the cut", () => {
  const own = [
    { text: " paste", startMs: 1200, endMs: 1700, timestampMs: 1400, confidence: null },
    { text: " it.", startMs: 2080, endMs: 2300, timestampMs: 2190, confidence: null },
  ];
  assert.deepEqual(
    captionsWithin(own, 1000, 2000).map((c) => [c.text, c.startMs, c.endMs]),
    [
      [" paste", 200, 700],
      [" it.", 800, 1000],
    ],
  );
  // And a first word the transcript times before the cut opens the scene.
  assert.equal(captionsWithin([{ text: " The", startMs: 1900, endMs: 2200, timestampMs: 2050, confidence: null }], 2000, 3000)[0]!.startMs, 0);
});

test("whisperLanguage maps the narration locale to what whisper.cpp expects", () => {
  assert.equal(whisperLanguage("en"), "en");
  assert.equal(whisperLanguage("nb"), "no");
  assert.equal(whisperLanguage("nb-NO"), "no");
  assert.equal(whisperLanguage("de-DE"), "de");
});

test("unspokenScenes finds the scenes the narration has no words for", () => {
  const texts = ["Here are three help pages in English.", "Open Kapi Desktop.", "It's in French now."];
  assert.deepEqual(unspokenScenes(texts, [0, 0, 1400, 2700]), [0]);
  assert.deepEqual(unspokenScenes(texts, [0, 2600, 4000, 4150]), [2]);
  assert.deepEqual(unspokenScenes(texts, [0, 2600, 4000, 5300]), []);
});
