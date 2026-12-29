import { useEffect, useRef } from "react";

/** The parts of the window where the picture starts to move and where it is done. */
const FROM = 0.85;
const TO = 0.4;
/** How long the card rests on each side, as a share of the way. */
const REST = 0.2;

/**
 * How far a card is swiped, from -1 (left) to 1 (right), when the centre of its
 * picture is at centre in a window of this height. The card comes into the window
 * on the left, turns while the whole phone is in view, and is on the right in the middle.
 */
export function swipeAt(centre: number, height: number): number {
  const way = (FROM - centre / height) / (FROM - TO);
  const moved = Math.min(1, Math.max(0, (way - REST) / (1 - 2 * REST)));
  // Slow at both ends, as a thumb moves a card.
  return moved * moved * (3 - 2 * moved) * 2 - 1;
}

/**
 * Sets --swipe on an element while the page scrolls (see .swipe-card in index.css).
 * Without it the card is on the right, which is also what somebody sees who asked
 * the system for less motion.
 */
export function useSwipe<T extends HTMLElement = HTMLDivElement>() {
  const ref = useRef<T>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const still = window.matchMedia("(prefers-reduced-motion: reduce)");
    let frame = 0;
    const draw = () => {
      frame = 0;
      if (still.matches) {
        el.style.removeProperty("--swipe");
        return;
      }
      const { top, height } = el.getBoundingClientRect();
      el.style.setProperty("--swipe", swipeAt(top + height / 2, window.innerHeight).toFixed(3));
    };
    const later = () => {
      frame ||= requestAnimationFrame(draw);
    };
    draw();
    window.addEventListener("scroll", later, { passive: true });
    window.addEventListener("resize", later);
    still.addEventListener("change", later);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("scroll", later);
      window.removeEventListener("resize", later);
      still.removeEventListener("change", later);
    };
  }, []);

  return ref;
}
