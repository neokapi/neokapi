import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vite-plus/test";
import { ReadOnlyNotice } from "../components/ReadOnlyNotice";

describe("the strip of a read-only workspace", () => {
  it("leads the owner to Billing", async () => {
    const onSubscribe = vi.fn();
    render(<ReadOnlyNotice reason="trial_ended" owner onSubscribe={onSubscribe} />);
    expect(screen.getByRole("region")).toHaveTextContent(
      "The trial of this workspace has ended. You can still read and export everything.",
    );
    await userEvent.click(screen.getByRole("button", { name: "Subscribe" }));
    expect(onSubscribe).toHaveBeenCalledOnce();
  });

  it("shows a member what the owner can do", () => {
    render(<ReadOnlyNotice reason="no_subscription" onSubscribe={vi.fn()} />);
    expect(screen.getByRole("region")).toHaveTextContent(
      "This workspace has no subscription. The owner can subscribe under Settings, Billing. You can still read and export everything.",
    );
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("sends the owner nowhere from the Billing page", () => {
    render(<ReadOnlyNotice reason="trial_ended" owner />);
    expect(screen.getByRole("region")).not.toHaveTextContent("Settings, Billing");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("offers the owner of a new workspace the trial", () => {
    render(<ReadOnlyNotice reason="trial_offered" owner onSubscribe={vi.fn()} />);
    expect(screen.getByRole("region")).toHaveTextContent(
      "The trial of this workspace has not started.",
    );
    expect(screen.getByRole("button", { name: "Start your trial" })).toBeInTheDocument();
  });

  it("offers the owner of a workspace with too many editors both ways out", async () => {
    const onSubscribe = vi.fn();
    const onOpenPeople = vi.fn();
    const why = { reason: "too_many_editors", editors: 3, seats: 1 } as const;
    const { rerender } = render(
      <ReadOnlyNotice {...why} owner onSubscribe={onSubscribe} onOpenPeople={onOpenPeople} />,
    );
    expect(screen.getByRole("region")).toHaveTextContent(
      "This workspace has 3 editors and pays for 1 seat. It is read-only until each editor has a seat. You can still read and export everything.",
    );
    await userEvent.click(screen.getByRole("button", { name: "Remove editors" }));
    expect(onOpenPeople).toHaveBeenCalledOnce();
    await userEvent.click(screen.getByRole("button", { name: "Add seats" }));
    expect(onSubscribe).toHaveBeenCalledOnce();

    rerender(<ReadOnlyNotice {...why} onSubscribe={onSubscribe} onOpenPeople={onOpenPeople} />);
    expect(screen.getByRole("region")).toHaveTextContent(
      "The owner can add seats under Settings, Billing, or remove editors under Settings, People.",
    );
    expect(screen.queryByRole("button")).toBeNull();
    rerender(<ReadOnlyNotice reason="too_many_editors" owner />);
    expect(screen.getByRole("region")).toHaveTextContent(
      "This workspace has more editors than paid seats.",
    );
  });

  it("offers the owner no new subscription for a payment that failed", () => {
    render(<ReadOnlyNotice reason="payment_failed" owner onSubscribe={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Open Billing" })).toBeInTheDocument();
  });
});
