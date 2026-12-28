// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vite-plus/test";

const setTelemetryEnabled = vi.fn(async (_enabled: boolean) => undefined);
vi.mock("../hooks/useApi", () => ({ api: { setTelemetryEnabled } }));
const showError = vi.fn();
vi.mock("../components/ErrorBanner", () => ({ useError: () => ({ showError }) }));

const { TelemetryDialog } = await import("../components/TelemetryDialog");

beforeEach(() => {
  vi.clearAllMocks();
});
afterEach(cleanup);

it.each([
  ["Yes, send it", true],
  ["No", false],
])("stores the answer %s", (label, enabled) => {
  const onClose = vi.fn();
  render(<TelemetryDialog onClose={onClose} />);
  fireEvent.click(screen.getByRole("button", { name: label }));
  expect(setTelemetryEnabled.mock.calls).toEqual([[enabled]]);
  expect(onClose).toHaveBeenCalledTimes(1);
});

it("leaves the question open when a person closes the dialog", () => {
  const onClose = vi.fn();
  render(<TelemetryDialog onClose={onClose} />);
  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  expect(onClose).toHaveBeenCalledTimes(1);
  expect(setTelemetryEnabled).not.toHaveBeenCalled();
});

it("gives both answers the same weight, and the focus to neither", () => {
  render(<TelemetryDialog onClose={vi.fn()} />);
  const yes = screen.getByRole("button", { name: "Yes, send it" });
  const no = screen.getByRole("button", { name: "No" });
  expect(yes.className).toBe(no.className);
  expect(document.activeElement).toBe(screen.getByRole("dialog"));
  expect(screen.getByRole("link").getAttribute("href")).toBe(
    "https://neokapi.github.io/reference/telemetry",
  );
});

it("shows that an answer could not be saved", async () => {
  setTelemetryEnabled.mockRejectedValueOnce(new Error("read-only"));
  render(<TelemetryDialog onClose={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "Yes, send it" }));
  await waitFor(() => expect(showError).toHaveBeenCalledTimes(1));
});
