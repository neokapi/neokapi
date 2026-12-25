import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EmailSwitches } from "../components/EmailSwitches";
import type { NotificationPreference } from "../types/api";

const preference = (category: string, email: boolean, sends?: boolean): NotificationPreference => ({
  category,
  channels: { web: true, email, push: false, desktop: false },
  sends_email: sends,
});

describe("EmailSwitches", () => {
  it("has a switch for each kind of email the server sends, and no other", () => {
    render(
      <EmailSwitches
        preferences={[
          preference("review", false, false),
          preference("task", true, true),
          preference("quality", false, true),
          preference("automation", true, true),
        ]}
        onChange={() => {}}
      />,
    );
    expect(screen.getAllByRole("switch")).toHaveLength(3);
    expect(screen.getByRole("switch", { name: "Changes to approve, and tasks" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Quality gates" })).not.toBeChecked();
    expect(screen.getByRole("switch", { name: "Work that stopped" })).toBeChecked();
  });

  it("says which kind the person turned off", async () => {
    const onChange = vi.fn();
    render(<EmailSwitches preferences={[preference("task", true, true)]} onChange={onChange} />);
    await userEvent.click(screen.getByRole("switch"));
    expect(onChange).toHaveBeenCalledWith("task", false);
  });

  it("names a kind of email it does not know by its category", () => {
    render(<EmailSwitches preferences={[preference("billing", true, true)]} onChange={vi.fn()} />);
    expect(screen.getByRole("switch", { name: "billing" })).toBeInTheDocument();
  });

  it("is not there when the server names no kind it sends", () => {
    const { container } = render(
      <EmailSwitches preferences={[preference("task", true)]} onChange={vi.fn()} />,
    );
    expect(container).toBeEmptyDOMElement();
  });
});
