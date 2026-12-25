import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "@testing-library/react";
import { FirstRun, type FirstRunProps } from "../home/FirstRun";

function show(extra: Partial<FirstRunProps> = {}) {
  const props = {
    workspaceName: "Acme",
    pendingFileCount: 0,
    onStartCreate: vi.fn(),
    onDropFiles: vi.fn(),
    ...extra,
  };
  return { ...render(<FirstRun {...props} />), props };
}

describe("FirstRun", () => {
  it("offers three ways to start", () => {
    show({ onInviteTeam: () => {}, onScanVoice: () => {}, serverUrl: "https://bw.example" });
    expect(screen.getByText("Build your brand starter pack with your AI")).toBeInTheDocument();
    expect(screen.getByText("Create or import a project")).toBeInTheDocument();
    expect(screen.getByText("Invite your team")).toBeInTheDocument();
  });

  it("composes the assistant prompt from workspace name and server URL", () => {
    show({ serverUrl: "https://bw.example" });
    const prompt = screen.getByTestId("starter-prompt").textContent ?? "";
    expect(prompt).toContain("Install the kapi skill");
    expect(prompt).toContain("the Acme workspace");
    expect(prompt).toContain("https://bw.example");
  });

  it("omits the server clause without a serverUrl", () => {
    show();
    const prompt = screen.getByTestId("starter-prompt").textContent ?? "";
    expect(prompt).toContain("connect this project to Bowrain.");
  });

  it("invites members from the invite card", () => {
    const onInviteTeam = vi.fn();
    show({ onInviteTeam });
    fireEvent.click(screen.getByTestId("onboarding-invite-btn"));
    expect(onInviteTeam).toHaveBeenCalledTimes(1);
  });

  it("offers the hosted context scan only where the server runs one", () => {
    const { unmount } = show();
    expect(screen.queryByTestId("onboarding-scan-brand")).not.toBeInTheDocument();
    unmount();

    const onScanVoice = vi.fn();
    show({ onScanVoice });
    fireEvent.click(screen.getByTestId("onboarding-scan-brand"));
    expect(onScanVoice).toHaveBeenCalledTimes(1);
  });

  it("starts a project from the create card, or with the files dropped on it", () => {
    const { props } = show({ pendingFileCount: 1 });
    fireEvent.click(screen.getByTestId("onboarding-create-btn"));
    expect(props.onStartCreate).toHaveBeenCalledTimes(1);
    const file = new File(["{}"], "en.json", { type: "application/json" });
    fireEvent.drop(screen.getByTestId("onboarding-dropzone"), { dataTransfer: { files: [file] } });
    expect(props.onDropFiles).toHaveBeenCalledWith([file]);
    expect(screen.getByText(/1 file ready to import/)).toBeInTheDocument();
  });

  it("offers a sample project", () => {
    const onCreateSampleProject = vi.fn();
    show({ onCreateSampleProject });
    fireEvent.click(screen.getByText(/try a sample project/i));
    expect(onCreateSampleProject).toHaveBeenCalledTimes(1);
  });
});
