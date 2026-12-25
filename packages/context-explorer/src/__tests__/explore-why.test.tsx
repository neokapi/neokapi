// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FocusPage } from "../explore/FocusPage";
import { ImpactPreview } from "../explore/ImpactPreview";
import { WhyPanel } from "../explore/WhyPanel";
import { makeExploreSource } from "../stories/explore-fixtures";
import { linkTo } from "../stories/fixtures";

const DECISION = { kind: "decision" as const, id: "web/en/faq.md|u-faq|fr" };
const scope = { project: "kapimart" };

describe("WhyPanel", () => {
  it("says which aspects this venue cannot trace, and does not guess them", async () => {
    render(<WhyPanel source={makeExploreSource()} block="faq" />);
    const voice = await screen.findByText("Voice profile");
    const aspect = voice.closest("[data-testid='why-aspect']") as HTMLElement;
    expect(within(aspect).getByText("Not available here")).toBeInTheDocument();
    expect(within(aspect).getByText("The server holds no kapi.yaml.")).toBeInTheDocument();
    expect(screen.getAllByText("Not available here")).toHaveLength(4);
    expect(screen.queryByText("Won")).not.toBeInTheDocument();
  });

  it("lists the layers finest first and marks the one that won", async () => {
    render(<WhyPanel source={makeExploreSource({ venue: "local" })} block="faq" />);
    const won = await screen.findByText("Won");
    expect(won.closest("li")).toHaveTextContent("profiles.kapimart.channels.web.voice");
    expect(screen.getAllByText("Not reached")).toHaveLength(2);
    expect(screen.getByText("60")).toBeInTheDocument();
  });

  it("docks beside a block's page", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    expect(await screen.findByTestId("why-panel")).toBeInTheDocument();
  });
});

describe("Decided under", () => {
  it("reads every rule as not available where the venue cannot reconstruct", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={DECISION}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    const table = await screen.findByTestId("decided-under");
    expect(within(table).getByText("Not reconstructed here")).toBeInTheDocument();
    for (const rule of ["point", "voice", "terms", "constraints"]) {
      const row = table.querySelector(`[data-rule="${rule}"]`) as HTMLElement;
      expect(within(row).getAllByText("Not available here")).toHaveLength(3);
    }
    expect(screen.getByText(/cannot reconstruct the context/)).toBeInTheDocument();
  });

  it("shows what moved, and offers the actions it is given", async () => {
    const onSendBack = vi.fn();
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource({ venue: "local" })}
        node={DECISION}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
        onSendBack={onSendBack}
      />,
    );
    const table = await screen.findByTestId("decided-under");
    const voice = table.querySelector('[data-rule="voice"]') as HTMLElement;
    expect(voice).toHaveTextContent("kapimart-web r3");
    expect(voice).toHaveTextContent("kapimart-web r4");
    expect(within(voice).getByText("Moved")).toBeInTheDocument();
    const point = table.querySelector('[data-rule="point"]') as HTMLElement;
    expect(within(point).getByText("Same")).toBeInTheDocument();
    expect(screen.getByText(/voice.update/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Send back" }));
    expect(onSendBack).toHaveBeenCalledWith(expect.objectContaining({ locale: "fr" }));
    expect(screen.getByRole("button", { name: "Re-draft" })).toBeDisabled();
  });
});

describe("ImpactPreview", () => {
  it("previews a term rule and lists the collections it reaches", async () => {
    render(<ImpactPreview source={makeExploreSource()} initial={{ term: "prod" }} />);
    expect(screen.getByRole("button", { name: "Preview" })).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Use instead"), "production");
    await userEvent.click(screen.getByRole("button", { name: "Preview" }));

    const table = await screen.findByTestId("impact-table");
    expect(within(table).getByText("Website")).toBeInTheDocument();
    expect(within(table).queryByText("Contracts")).not.toBeInTheDocument();
    expect(screen.getByText("approvals going stale")).toBeInTheDocument();
    expect(screen.getByTestId("impact-over-limit")).toHaveTextContent(/not measured here/);

    await userEvent.click(screen.getByRole("radio", { name: "All collections" }));
    expect(within(table).getByText("Contracts")).toBeInTheDocument();

    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Edit change" }));
    expect(screen.getByRole("button", { name: "Preview" })).toBeEnabled();
  });

  it("applies through the surface when it offers to", async () => {
    const onApply = vi.fn();
    render(
      <ImpactPreview
        source={makeExploreSource()}
        initial={{ term: "prod", replacement: "production" }}
        onApply={onApply}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Preview" }));
    await userEvent.click(await screen.findByRole("button", { name: "Apply" }));
    expect(onApply).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "term_rule", term: "prod", replacement: "production" }),
    );
  });
});
