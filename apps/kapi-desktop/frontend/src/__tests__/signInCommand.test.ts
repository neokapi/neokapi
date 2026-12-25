import { describe, expect, it } from "vite-plus/test";

import { signInCommand } from "../components/VenuePreviewSheet";

describe("signInCommand", () => {
  it.each([
    [undefined, "kapi auth login"],
    ["https://app.bowrain.cloud", "kapi auth login --server https://app.bowrain.cloud"],
    ["http://localhost:8080/acme", "kapi auth login --server http://localhost:8080/acme"],
    ["https://x.example;id", "kapi auth login --server 'https://x.example;id'"],
    ["https://x.example/it's", "kapi auth login --server 'https://x.example/it'\\''s'"],
  ])("writes %s as one argument", (url, command) => {
    expect(signInCommand(url)).toBe(command);
  });
});
