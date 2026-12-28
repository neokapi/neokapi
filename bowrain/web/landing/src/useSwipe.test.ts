import { describe, expect, it } from "vite-plus/test";
import { swipeAt } from "./useSwipe";

describe("swipeAt", () => {
  const height = 1000;

  it("is on the left while the picture comes into the window", () => {
    expect(swipeAt(1400, height)).toBe(-1);
    expect(swipeAt(800, height)).toBe(-1);
  });

  it("is on the right from the middle of the window up", () => {
    expect(swipeAt(480, height)).toBe(1);
    expect(swipeAt(-300, height)).toBe(1);
  });

  it("is upright halfway, and only moves to the right while the page scrolls down", () => {
    expect(swipeAt(625, height)).toBeCloseTo(0);
    let last = -1;
    for (let centre = 1000; centre >= 400; centre -= 10) {
      const now = swipeAt(centre, height);
      expect(now).toBeGreaterThanOrEqual(last);
      last = now;
    }
  });
});
