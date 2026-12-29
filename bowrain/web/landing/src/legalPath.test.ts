import { describe, expect, it } from "vite-plus/test";
import { legalFile } from "./legalPath";

describe("legalFile", () => {
  it.each([
    ["/terms", "/", "/terms.html"],
    ["/privacy/", "/", "/privacy.html"],
    ["/web/prs/1/bowrain/terms/", "/web/prs/1/bowrain/", "/web/prs/1/bowrain/terms.html"],
  ])("opens the file for %s", (path, base, file) => {
    expect(legalFile(path, base)).toBe(file);
  });

  it.each(["/", "/terms.html", "/terms/more", "/term", "/docs/terms"])("leaves %s", (path) => {
    expect(legalFile(path, "/")).toBeUndefined();
  });
});
