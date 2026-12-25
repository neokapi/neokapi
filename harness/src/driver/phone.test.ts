import test from "node:test";
import assert from "node:assert/strict";
import { clipFilter, cutAround, gestureStarts, touchTimes } from "./phone.ts";

const line = (at: string, what = 'Sending UIEvent type: 0; to window: <UIWindow: 0x1>') =>
  `2026-12-25 03:34:${at} Db Bowrain[123:456] [com.apple.UIKit:EventDispatch] ${what}`;

test("the touches come from the lines that deliver one", () => {
  const log = [
    "Filtering the log data using ...",
    "Timestamp               Ty Process[PID:TID]",
    line("09.123"),
    line("09.139456"),
    line("09.200", "Sent UIEvent"),
    "",
  ].join("\n");
  const at = new Date("2026-12-25T03:34:09.123").getTime();
  assert.deepEqual(touchTimes(log), [at, at + 16]);
});

test("a pause between touches starts another gesture", () => {
  assert.deepEqual(gestureStarts([1000, 1016, 1200, 1900, 1916]), [1000, 1900]);
  assert.deepEqual(gestureStarts([]), []);
});

test("the cut puts the gesture on its word", () => {
  assert.deepEqual(cutAround(9.5, 2), { from: 7.5, leadIn: 0 });
  // The recording started one second too late: its first frame stands that long.
  assert.deepEqual(cutAround(1, 2), { from: 0, leadIn: 1 });
});

test("a clip has a steady rate before it is cut, and its full length", () => {
  const filter = clipFilter({ from: 7.5, leadIn: 0 }, 5).split(",");
  assert.equal(filter[0], "fps=30");
  assert.equal(filter[1], "trim=start=7.500");
  assert.equal(filter.at(-1), "trim=duration=5.000");
});
