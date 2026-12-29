import type { FeedEntry } from "@neokapi/bowrain-client";
import { expect, it } from "vite-plus/test";

import { actorName } from "./labels";

const by = (kind: string, name: string) =>
  actorName({ kind: "push", actor: { id: "u1", kind, name } } as unknown as FeedEntry);

it("shows the tool of a token as words", () => {
  expect(by("tool", "neokapi-ci")).toBe("Neokapi CI");
  expect(by("tool", "context-scan")).toBe("Context scan");
});

it("leaves a member's name as it is", () => {
  expect(by("person", "Ada-Marie ci")).toBe("Ada-Marie ci");
});
