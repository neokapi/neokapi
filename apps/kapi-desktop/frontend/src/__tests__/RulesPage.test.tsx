import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { RulesPage } from "../components/RulesPage";
import { api } from "../hooks/useApi";

describe("Context → Rules", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the kept rules with who kept each", async () => {
    vi.spyOn(api, "keptRules").mockResolvedValue([
      {
        kind: "word",
        rule: "Write Sign in, not Login.",
        applies: "the whole project",
        kept_by: { kind: "person", name: "Ada" },
        kept_at: "2026-12-24T09:00:00Z",
      },
    ]);
    render(<RulesPage tabID="t1" onNavigate={vi.fn()} />);
    expect(await screen.findByText("Write Sign in, not Login.")).toBeInTheDocument();
    expect(screen.getByText("Ada")).toBeInTheDocument();
  });

  it("leads to the terms and the voice, which the other rules come from", async () => {
    vi.spyOn(api, "keptRules").mockResolvedValue([]);
    const onNavigate = vi.fn();
    render(<RulesPage tabID="t1" onNavigate={onNavigate} />);
    await userEvent.click(await screen.findByRole("button", { name: "Terms" }));
    await userEvent.click(screen.getByRole("button", { name: "Voice" }));
    expect(onNavigate.mock.calls).toEqual([["context:terms"], ["context:voice"]]);
  });
});
