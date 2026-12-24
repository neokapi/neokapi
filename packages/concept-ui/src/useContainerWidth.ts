import { useLayoutEffect, useRef, useState } from "react";
import type { RefObject } from "react";

/**
 * Measures an element's own width rather than the viewport's, so a view picks
 * its layout from the room it has. Returns [ref, width]; width is 0 until the
 * first measurement, and stays 0 where ResizeObserver and layout are
 * unavailable, such as in jsdom.
 */
export function useContainerWidth<T extends HTMLElement = HTMLDivElement>(): [
  RefObject<T | null>,
  number,
] {
  const ref = useRef<T | null>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    setWidth(el.getBoundingClientRect().width);
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) setWidth(entry.contentRect.width);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, width];
}
