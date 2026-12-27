// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { cleanup, render, screen } from "@testing-library/react";
import { LicensesDialog } from "../components/composites/licenses-dialog";

const answer = (body: string, type: string, status = 200) =>
  new Response(body, { status, headers: { "content-type": type } });

function open(files: Record<string, Response>) {
  vi.stubGlobal("fetch", async (path: string) => files[path] ?? answer("", "text/plain", 404));
  render(<LicensesDialog open onOpenChange={() => {}} />);
}

describe("LicensesDialog", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows the license of the app first, then those of the packages", async () => {
    open({
      "/licenses/libraries.txt": answer("Kapi\n\nApache License", "text/plain; charset=utf-8"),
      "/licenses/packages.md": answer("# Licenses\n\n## react", "text/markdown"),
    });
    const texts = await screen.findByLabelText("License texts");
    expect(texts.textContent).toBe("Kapi\n\nApache License\n\n# Licenses\n\n## react");
  });

  it("says so in a build without the texts, where the server answers with its page", async () => {
    const page = () => answer("<!doctype html><div id=root>", "text/html");
    open({ "/licenses/libraries.txt": page(), "/licenses/packages.md": page() });
    await screen.findByText("This build of the app does not contain the license texts.");
    expect(screen.queryByLabelText("License texts")).toBeNull();
  });
});
