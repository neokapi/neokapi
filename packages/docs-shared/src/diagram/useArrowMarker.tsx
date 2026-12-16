import { useId } from "react";

// SVG rotates a right-facing marker to follow the final segment of each edge.
// IDs share the document scope, including when one page repeats a diagram.
export function useArrowMarker(className = "kdx-arrow") {
  const id = `kdx-arrow-${useId()}`;
  return {
    url: `url(#${id})`,
    defs: (
      <defs>
        <marker id={id} markerWidth="7" markerHeight="7" refX="5.5" refY="3" orient="auto">
          <path d="M0,0 L6,3 L0,6 Z" className={className} />
        </marker>
      </defs>
    ),
  };
}
