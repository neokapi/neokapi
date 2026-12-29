import { render, screen, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect } from "vite-plus/test";
import { VoicePage } from "../components/VoicePage";
import { valueSetsFixture, voiceFixture } from "./voiceFixture";

describe("VoicePage", () => {
  it("lists every declared point, the project's own first", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    const rows = screen.getAllByTestId("voice-point-row");
    expect(rows.map((r) => r.textContent?.split("\n")[0])).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("project default");
    expect(rows[1]).toHaveTextContent("campaign");
    expect(rows[2]).toHaveTextContent("support");
  });

  it("names the binding that selected the profile", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    // The binding sits on its own quiet line as a plain phrase; the recipe key
    // and the store path are its tooltip.
    expect(screen.getByTestId("voice-binding")).toHaveTextContent(
      "Bound in the project's defaults",
    );
  });

  it("draws the shared coordinates once and each row's differences", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    const shared = screen.getByTestId("voice-shared-coordinates");
    expect(
      [...shared.querySelectorAll("[data-slot='coordinate-chip']")].map((c) =>
        c.getAttribute("data-axis"),
      ),
    ).toEqual(["brand"]);
    const rows = screen.getAllByTestId("voice-point-row");
    expect(rows[0].querySelector("[data-slot='coordinate-chip']")).toBeNull();
    expect(
      [...rows[2].querySelectorAll("[data-slot='coordinate-chip']")].map((c) =>
        c.getAttribute("data-axis"),
      ),
    ).toEqual(["product"]);
  });

  it("draws the skipped binding and what governs in its place", async () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    await userEvent.click(screen.getByRole("button", { name: /campaign/ }));

    const chain = screen.getByTestId("voice-chain");
    expect(chain).toHaveTextContent("campaign");
    expect(chain).toHaveTextContent("window closed");
    expect(chain).toHaveTextContent("2026-08-29");
    // The profile that governs instead is named, so the reader is not left to
    // infer that nothing does.
    expect(chain).toHaveTextContent("project default");
    expect(screen.getByTestId("voice-validity")).toHaveTextContent("expired");
  });

  it("renders tone, style patterns and examples", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    expect(within(screen.getByTestId("voice-personality")).getByText("clear")).toBeInTheDocument();

    const patterns = screen.getAllByTestId("voice-pattern");
    // The human-readable description is the label; the regex is behind a tooltip.
    expect(patterns[0]).toHaveTextContent("Corporate filler.");
    expect(patterns[0]).toHaveTextContent("up to 2 per 1000 words");

    expect(screen.getAllByTestId("voice-example")[0]).toHaveTextContent("Use the portal.");
  });

  it("renders the locale, channel and persona overrides as themselves", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    expect(screen.getByText("By language")).toBeInTheDocument();
    expect(screen.getByText("nb-NO")).toBeInTheDocument();
    expect(screen.getByText("By channel")).toBeInTheDocument();
    expect(screen.getByText("docs")).toBeInTheDocument();
    expect(screen.getByText("By persona")).toBeInTheDocument();
    expect(screen.getByText("support-agent")).toBeInTheDocument();
  });

  it("carries the guide a tool reads", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    expect(screen.getByText(/Write as Northsea/)).toBeInTheDocument();
  });

  it("says so when nothing binds at a point", async () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    await userEvent.click(screen.getByRole("button", { name: /support/ }));
    expect(screen.getByText("No voice profile binds at this point")).toBeInTheDocument();
  });

  it("offers to edit the profile the point resolves to", async () => {
    render(<VoicePage tabID="t1" result={voiceFixture} valueSets={valueSetsFixture} />);
    await userEvent.click(screen.getByTestId("voice-edit"));
    expect(screen.getByTestId("voice-editor")).toHaveTextContent("northsea");
  });

  it("offers to give an inheriting point its own voice", async () => {
    render(<VoicePage tabID="t1" result={voiceFixture} valueSets={valueSetsFixture} />);
    await userEvent.click(screen.getAllByTestId("voice-point-row")[1]);
    expect(screen.getByTestId("voice-edit")).toHaveTextContent("Give this point its own voice");
  });

  it("refuses to edit a binding no file edit reaches", () => {
    const pack = structuredClone(voiceFixture);
    pack.points[0].edit = {
      writable: false,
      exists: false,
      inherited: false,
      reason: 'defaults.voice binds the "technical-docs" starter pack.',
    };
    render(<VoicePage tabID="t1" result={pack} valueSets={valueSetsFixture} />);
    expect(screen.getByTestId("voice-edit")).toBeDisabled();
    expect(screen.getByTestId("voice-edit-reason")).toHaveTextContent("starter pack");
  });

  it("renders read-only when editing is off", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} editable={false} />);
    expect(screen.queryByTestId("voice-edit")).not.toBeInTheDocument();
  });

  it("reads as complete for a project with a single point", () => {
    render(
      <VoicePage tabID="t1" result={{ at: voiceFixture.at, points: [voiceFixture.points[0]] }} />,
    );
    expect(screen.getAllByTestId("voice-point-row")).toHaveLength(1);
    expect(screen.getByTestId("voice-detail")).toBeInTheDocument();
    expect(screen.queryByText(/did not load/)).not.toBeInTheDocument();
  });

  it("marks each pattern list of a language as its own or the voice's", () => {
    render(<VoicePage tabID="t1" result={voiceFixture} />);
    const nb = screen.getByTestId("voice-locale-nb-NO");
    expect(nb).toHaveTextContent("Never writeOwn list");
    expect(nb).toHaveTextContent("Plays the task down.");
    expect(nb).toHaveTextContent("Always writeThe voice's list");
    const de = screen.getByTestId("voice-locale-de-DE");
    expect(de).toHaveTextContent("Never writeOwn listNo pattern applies in this language.");
    expect(de).toHaveTextContent("Voiceany");
  });
});
