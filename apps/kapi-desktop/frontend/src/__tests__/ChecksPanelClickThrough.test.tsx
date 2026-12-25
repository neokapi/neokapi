import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { ChecksPanel } from "../components/ChecksPanel";
import { ErrorProvider } from "../components/ErrorBanner";
import type { CheckRunResult } from "../types/api";

const result: CheckRunResult = {
  pass: false,
  verdict: "failed",
  score: 72,
  files: [
    {
      path: "/p/docs/help/billing.json",
      doc: "docs/help/billing.json",
      findings: [
        {
          category: "placeholder",
          fails: true,
          message: "The target drops {count}.",
          block_id: "b2",
          field: "target",
          rule: "{count}",
          point: "",
          collection: "App",
        },
        {
          category: "voice",
          fails: true,
          message: 'Say "sign in" rather than "log in".',
          original_text: "log in",
          block_id: "b1",
          field: "source",
          replacement: "sign in",
          rule: "log in",
          point: "support/docs",
          collection: "Docs",
        },
      ],
    },
  ],
};

const choose = (i: number) => userEvent.click(screen.getAllByTestId("finding-row")[i]);

describe("ChecksPanel click-through", () => {
  it("names the rule that fired", async () => {
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" result={result} />
      </ErrorProvider>,
    );
    expect(screen.getByTestId("finding-rule")).toHaveTextContent("{count}");
    await choose(1);
    expect(screen.getByTestId("finding-rule")).toHaveTextContent("log in");
  });

  it("opens Context at the finding's point, carrying the rule", async () => {
    const onOpenContext = vi.fn();
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" result={result} onOpenContext={onOpenContext} />
      </ErrorProvider>,
    );
    await choose(1);
    const point = screen.getByTestId("finding-point");
    expect(point).toHaveTextContent("support/docs");
    await userEvent.click(point);
    expect(onOpenContext).toHaveBeenCalledWith({
      coordinate: "support/docs",
      collection: "Docs",
      path: "/p/docs/help/billing.json",
      rule: "log in",
    });
  });

  it("names the project's own point rather than leaving it blank", async () => {
    const onOpenContext = vi.fn();
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" result={result} onOpenContext={onOpenContext} />
      </ErrorProvider>,
    );
    const point = screen.getByTestId("finding-point");
    expect(point).toHaveTextContent("project default");
    await userEvent.click(point);
    expect(onOpenContext).toHaveBeenCalledWith({
      coordinate: undefined,
      collection: "App",
      path: "/p/docs/help/billing.json",
      rule: "{count}",
    });
  });

  it("renders without the click-through when no handler is given", () => {
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" result={result} />
      </ErrorProvider>,
    );
    expect(screen.queryByTestId("finding-point")).not.toBeInTheDocument();
    expect(screen.getByTestId("finding-rule")).toBeInTheDocument();
  });
});
