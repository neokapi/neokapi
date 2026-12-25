import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { ReviewDigestPage } from "../components/ReviewDigestPage";
import { api } from "../hooks/useApi";
import { CONTEXT_DIGEST, EMPTY_DIGEST } from "../stories/fixtures/contextDigest";

describe("Review of a project without a folder", () => {
  afterEach(() => vi.restoreAllMocks());

  it("reads the digest, which has no files to count uses in", async () => {
    vi.spyOn(api, "projectContextDigest").mockResolvedValue(CONTEXT_DIGEST);
    const questions = vi.spyOn(api, "rulesDecideView");
    render(<ReviewDigestPage tabID="t1" onNavigate={vi.fn()} />);
    expect(screen.getByRole("heading", { name: "Review" })).toBeInTheDocument();
    expect(await screen.findByRole("listbox", { name: "Suggestions" })).toBeInTheDocument();
    expect(questions).not.toHaveBeenCalled();
  });

  it("leads to the assistants from an empty digest", async () => {
    vi.spyOn(api, "projectContextDigest").mockResolvedValue(EMPTY_DIGEST);
    const onNavigate = vi.fn();
    render(<ReviewDigestPage tabID="t1" onNavigate={onNavigate} />);
    await userEvent.click(await screen.findByRole("button", { name: "Connect an assistant" }));
    expect(onNavigate).toHaveBeenCalledWith("settings:assistants");
  });
});
