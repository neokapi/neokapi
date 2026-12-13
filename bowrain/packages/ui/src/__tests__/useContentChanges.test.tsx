/**
 * The change loop against the project's change service: a change whose
 * translation moved is held for the stale prompt with what the person was
 * doing, lands once when they apply it again, and leaves the translation as it
 * stands when they keep it.
 */
import { describe, it, expect, vi } from "vite-plus/test";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { ChangeRefusedError } from "@neokapi/editor";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import { useContentChanges } from "../hooks/useContentChanges";
import { setTranslation } from "../api/contentChanges";
import { createMockAdapter } from "../stories/mock-adapter";
import { mockRevision } from "../stories/mockContentChanges";
import type { BlockInfo, Workspace } from "../types/api";

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo Workspace",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

const block: BlockInfo = {
  id: "b1",
  source: "Hello",
  targets: { fr: { text: "Bonjour", status: "translated" } },
  translatable: true,
  has_spans: false,
  properties: {},
};

function setup() {
  const adapter = createMockAdapter([structuredClone(block)]);
  const wrapper = ({ children }: { children: ReactNode }) => (
    <ApiProvider adapter={adapter}>
      <WorkspaceProvider initialWorkspace={workspace}>{children}</WorkspaceProvider>
    </ApiProvider>
  );
  const hook = renderHook(() => useContentChanges("proj-1"), { wrapper });
  return { adapter, hook };
}

/** A save of `text` on the revision the person read, after someone else saved. */
async function staleSave(
  adapter: ReturnType<typeof setup>["adapter"],
  hook: ReturnType<typeof setup>["hook"],
  text: string,
  onKept?: () => void,
) {
  const rendered = mockRevision(block, "fr");
  adapter.editElsewhere("b1", "fr", `${text} (theirs)`);
  await act(async () => {
    await hook.result.current.sender.send(
      [setTranslation("messages.json", block, "fr", { text }, rendered)],
      { context: { action: "save", locale: "fr", mine: text }, onKept },
    );
  });
}

describe("useContentChanges", () => {
  it("holds a save over a moved translation with what the person meant", async () => {
    const { adapter, hook } = setup();
    await staleSave(adapter, hook, "Salut");
    const held = hook.result.current.sender.stale;
    expect(held?.context).toEqual({ action: "save", locale: "fr", mine: "Salut" });
    expect(held?.current.text).toBe("Salut (theirs)");
    expect(adapter.opsOf("set_content")).toHaveLength(1);
  });

  it("holds only the latest change", async () => {
    const { adapter, hook } = setup();
    await staleSave(adapter, hook, "Salut");
    await staleSave(adapter, hook, "Coucou");
    expect(hook.result.current.sender.stale?.context?.mine).toBe("Coucou");
  });

  it("answers a prompt once, however often it is clicked", async () => {
    const { adapter, hook } = setup();
    await staleSave(adapter, hook, "Salut");
    const sender = hook.result.current.sender;
    await act(async () => {
      await Promise.all([sender.reapply(), sender.reapply(), sender.discard()]);
    });
    expect(adapter.opsOf("set_content")).toHaveLength(2);
    expect(hook.result.current.sender.stale).toBeNull();
  });

  it("keeps the translation as it stands when the person keeps it", async () => {
    const { adapter, hook } = setup();
    const onKept = vi.fn();
    await staleSave(adapter, hook, "Salut", onKept);
    await act(async () => {
      await hook.result.current.sender.discard();
    });
    expect(onKept).toHaveBeenCalledTimes(1);
    expect(adapter.opsOf("set_content")).toHaveLength(1);
    expect(hook.result.current.sender.stale).toBeNull();
  });

  it("refuses a change that names no revision with ChangeRefusedError", async () => {
    const { adapter, hook } = setup();
    const rendered = mockRevision(block, "fr");
    adapter.editElsewhere("b1", "fr", "Moved");
    await expect(
      hook.result.current.apply([
        setTranslation("messages.json", block, "fr", { text: "Salut" }, rendered),
      ]),
    ).rejects.toBeInstanceOf(ChangeRefusedError);
  });
});
