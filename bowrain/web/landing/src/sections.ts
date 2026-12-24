import type { SectionSpec } from "./sectionSignals";

// Stable section IDs and analytics positions. Position follows the intended
// reading order, independently of DOM placement. Keep these as module constants:
// useSectionSignals uses each object as an effect dependency.
export const SECTION_HERO: SectionSpec = { id: "hero", position: 1 };
export const SECTION_LOOP: SectionSpec = { id: "loop", position: 2 };
export const SECTION_APPS: SectionSpec = { id: "apps", position: 3 };
export const SECTION_SOURCES: SectionSpec = { id: "sources", position: 4 };
export const SECTION_OPEN_SOURCE: SectionSpec = { id: "open-source", position: 5 };
export const SECTION_PLANS: SectionSpec = { id: "pricing", position: 6 };
