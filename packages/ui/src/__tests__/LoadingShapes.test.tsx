// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import {
  DetailShape,
  DocumentShape,
  FieldsShape,
  LinesShape,
  ListDetailShape,
  LoadingFrame,
  PageHeaderShape,
  RowsShape,
  SearchShape,
  TableShape,
} from "../components/LoadingShapes";
import { Skeleton } from "../components/ui/skeleton";

const SHAPES = {
  DetailShape: <DetailShape />,
  DocumentShape: <DocumentShape />,
  FieldsShape: <FieldsShape />,
  LinesShape: <LinesShape />,
  ListDetailShape: <ListDetailShape above={<SearchShape />} />,
  PageHeaderShape: <PageHeaderShape subtitle actions={2} />,
  RowsShape: <RowsShape mark="avatar" second trail />,
  SearchShape: <SearchShape />,
  TableShape: <TableShape second />,
};

afterEach(cleanup);

/** What a screen reader finds to read: the scroll areas add style sheets, which it passes over. */
function textIn(container: HTMLElement) {
  const copy = container.cloneNode(true) as HTMLElement;
  for (const sheet of copy.querySelectorAll("style")) sheet.remove();
  return copy.textContent;
}

describe("the shapes of a first load", () => {
  it.each(Object.entries(SHAPES))("%s is one status with the text Loading", (_, shape) => {
    const { container } = render(shape);
    expect(screen.getAllByRole("status")).toHaveLength(1);
    expect(textIn(container)).toBe("Loading");
  });

  it("is one status for a page made of several shapes", () => {
    const { container } = render(
      <LoadingFrame>
        <PageHeaderShape />
        <TableShape />
        <LoadingFrame>
          <RowsShape />
        </LoadingFrame>
      </LoadingFrame>,
    );
    expect(screen.getAllByRole("status")).toHaveLength(1);
    expect(textIn(container)).toBe("Loading");
  });

  it("moves only for a reader who has not asked for less motion", () => {
    const { container } = render(<Skeleton />);
    const animated = [...(container.firstElementChild?.classList ?? [])].filter((c) =>
      c.includes("animate-"),
    );
    expect(animated.length).toBeGreaterThan(0);
    for (const c of animated) expect(c).toMatch(/^motion-safe:/);
  });
});
