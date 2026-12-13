import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConnectionIndicator } from "../components/ConnectionIndicator";

describe("ConnectionIndicator", () => {
  it("says nothing while connected", () => {
    const { container } = render(<ConnectionIndicator connectionState="connected" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("says nothing on the web, where the seam reports no state", () => {
    const { container } = render(<ConnectionIndicator />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the offline state", () => {
    render(<ConnectionIndicator connectionState="offline" />);
    expect(screen.getByTestId("connection-offline")).toBeInTheDocument();
    expect(screen.getByText("Offline")).toBeInTheDocument();
  });

  it("drops the offline indicator once the connection is back", () => {
    const { rerender } = render(<ConnectionIndicator connectionState="offline" />);
    expect(screen.getByTestId("connection-offline")).toBeInTheDocument();

    rerender(<ConnectionIndicator connectionState="connected" />);
    expect(screen.queryByTestId("connection-offline")).not.toBeInTheDocument();
  });

  it("reports an attempt in flight in place of Retry", () => {
    render(<ConnectionIndicator connectionState="reconnecting" onRetryConnection={vi.fn()} />);
    expect(screen.getByTestId("connection-offline")).toBeInTheDocument();
    expect(screen.getByTestId("connection-reconnecting")).toHaveTextContent("Reconnecting");
    expect(screen.queryByTestId("connection-retry")).not.toBeInTheDocument();
  });

  it("shows nothing for the first connection, which the sign-in screen reports", () => {
    const { container } = render(<ConnectionIndicator connectionState="connecting" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the disconnected state as neither offline nor reconnecting", () => {
    const { container } = render(<ConnectionIndicator connectionState="disconnected" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("offers Retry only when the host can attempt one", async () => {
    const user = userEvent.setup();
    const onRetryConnection = vi.fn();
    const { rerender } = render(<ConnectionIndicator connectionState="offline" />);
    expect(screen.queryByTestId("connection-retry")).not.toBeInTheDocument();

    rerender(
      <ConnectionIndicator connectionState="offline" onRetryConnection={onRetryConnection} />,
    );
    await user.click(screen.getByTestId("connection-retry"));
    expect(onRetryConnection).toHaveBeenCalledTimes(1);
  });
});
