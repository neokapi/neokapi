import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConnectAssistant } from "../components/ConnectAssistant";

describe("ConnectAssistant", () => {
  it("copies the three commands for a project folder", async () => {
    const user = userEvent.setup();
    render(<ConnectAssistant serverUrl="https://app.bowrain.cloud" />);
    const copied = async (name: string) => {
      await user.click(screen.getByRole("button", { name }));
      return navigator.clipboard.readText();
    };
    expect(await copied("Copy the command to install")).toBe(
      "brew install neokapi/tap/bowrain-cli",
    );
    expect(await copied("Copy the command to sign in")).toBe("kapi auth login");
    expect(await copied("Copy the command to connect")).toBe("kapi connect");
  });

  it("signs in to the server of the workspace", () => {
    render(<ConnectAssistant serverUrl="https://bowrain.example.com" />);
    expect(
      screen.getByText("kapi auth login --server https://bowrain.example.com"),
    ).toBeInTheDocument();
  });

  it("has the address of the server for an assistant without files", async () => {
    const user = userEvent.setup();
    const onCreateToken = vi.fn();
    render(
      <ConnectAssistant serverUrl="https://bowrain.example.com" onCreateToken={onCreateToken} />,
    );
    await user.click(screen.getByRole("tab", { name: "Without files" }));
    await user.click(screen.getByRole("button", { name: "Copy the settings" }));
    expect(JSON.parse(await navigator.clipboard.readText())).toEqual({
      mcpServers: {
        bowrain: {
          type: "http",
          url: "https://bowrain.example.com/mcp/",
          headers: { Authorization: "Bearer <token>" },
        },
      },
    });
    await user.click(screen.getByRole("button", { name: "Open API tokens" }));
    expect(onCreateToken).toHaveBeenCalledOnce();
  });

  it("leaves the text on the page when the browser rejects the clipboard", async () => {
    const user = userEvent.setup();
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValueOnce(new Error("no"));
    render(<ConnectAssistant />);
    await user.click(screen.getByRole("button", { name: "Copy the command to connect" }));
    expect(screen.getByText("kapi connect")).toBeInTheDocument();
    expect(screen.queryByText("Copied")).not.toBeInTheDocument();
  });
});
