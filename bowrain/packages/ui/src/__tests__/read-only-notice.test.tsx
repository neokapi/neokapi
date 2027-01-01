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

  it("offers the owner no new subscription for a payment that failed", () => {
    render(<ReadOnlyNotice reason="payment_failed" owner onSubscribe={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Open Billing" })).toBeInTheDocument();
  });
});
