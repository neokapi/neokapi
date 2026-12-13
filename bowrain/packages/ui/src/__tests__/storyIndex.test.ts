// The route this platform serves a collection's Storybook index at. The story
// helpers themselves are tested in @neokapi/editor.
import { describe, it, expect } from "vite-plus/test";

import { storyIndexURL } from "../components/editor/storyIndex";

describe("story index URL", () => {
  // The index comes through this project's own API. The browser cannot fetch it
  // from the customer's host: connect-src names 'self', and that host has no
  // reason to send Access-Control-Allow-Origin.
  it("reads the index through the project's API, per collection", () => {
    expect(storyIndexURL("bowrain-hq", "proj-1", "main", "col-9")).toBe(
      "/api/v1/bowrain-hq/proj-1/collections/main/col-9/preview/index",
    );
  });
});
