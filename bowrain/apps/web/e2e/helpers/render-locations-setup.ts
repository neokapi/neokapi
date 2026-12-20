/**
 * Global setup for a render-location run: removes the map an earlier run
 * wrote, so the run writes only what it saw.
 */
import { rmSync } from "node:fs";

export default function setup(): void {
  const out = process.env.KAPI_RENDER_LOCATIONS;
  if (out) rmSync(out, { force: true });
}
