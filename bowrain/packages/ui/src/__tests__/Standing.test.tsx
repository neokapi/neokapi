import { describe, expect, it } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { LanguageStanding, ProjectStanding, ProjectStandings } from "../home/Standing";
import type { LocaleTranslationStats } from "../types/api";

const language = (locale: string, approved: number, translated: number, failing = 0) =>
  ({
    locale,
    total_blocks: 200,
    translated_blocks: translated,
    approved_blocks: approved,
    failing_checks: failing,
  }) as LocaleTranslationStats;

/** The widths of a bar: what is translated, and what is approved. */
const widths = (root: Element) =>
  [...root.querySelectorAll<HTMLElement>("[style]")].map((s) => s.style.width);

describe("how the translations stand", () => {
  it("names each language with its share, and links it", () => {
    render(
      <LanguageStanding
        languages={[language("de", 50, 150, 3), language("nb", 0, 0)]}
        link={({ locale, failing }, props) => (
          <a href={`#${locale}${failing ? "/failing" : ""}`} {...props} />
        )}
      />,
    );
    const [german, norwegian] = screen.getAllByRole("listitem");
    expect(screen.getByRole("link", { name: "German" })).toHaveAttribute("href", "#de");
    expect(german).toHaveTextContent("50 of 200 approved · 3 fail a check");
    expect(screen.getByRole("link", { name: "3 fail a check" })).toHaveAttribute(
      "href",
      "#de/failing",
    );
    expect(widths(german)).toEqual(["75%", "25%"]);
    expect(norwegian).toHaveTextContent("0 of 200 approved");
    expect(norwegian).not.toHaveTextContent("fail");
  });

  it("adds the languages of a project up", () => {
    render(
      <ProjectStandings>
        <ProjectStanding
          name="Travel"
          languages={2}
          stats={[language("de", 50, 150), language("nb", 150, 200)]}
          link={(props) => <a href="#travel" {...props} />}
        />
        <ProjectStanding name="Notes" languages={0} link={(props) => <a href="#n" {...props} />} />
      </ProjectStandings>,
    );
    const [travel, notes] = screen.getAllByRole("listitem");
    expect(travel).toHaveTextContent("Travel2 languages");
    expect(widths(travel)).toEqual(["87.5%", "50%"]);
    expect(notes).toHaveTextContent("NotesSource only");
    expect(widths(notes)).toEqual([]);
  });
});
