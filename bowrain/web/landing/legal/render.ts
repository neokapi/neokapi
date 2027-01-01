import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import Markdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import plans from "../src/generated/plans.json" with { type: "json" };
import { COMPANY, LIABILITY_FLOOR, VERSION } from "./company.ts";

/** The pages. Each has <name>.md here and <name>.html beside index.html. */
export const LEGAL_PAGES = ["terms", "privacy"] as const;
export type LegalPage = (typeof LEGAL_PAGES)[number];

const number = (n: number) => n.toLocaleString("en-US");
const dollars = (cents: number) => `$${number(cents / 100)}`;

/** The rows of the table of the plans that a customer can buy. */
function planRows(): string {
  const rows = plans.plans.flatMap((plan) => {
    if (!plan.selfServe || !plan.priceCents) return [];
    const members =
      plan.maxMembers < 0
        ? "All included"
        : plan.maxMembers === 1
          ? "One person"
          : `Up to ${number(plan.maxMembers)}`;
    return [
      `| ${plan.name} | ${dollars(plan.priceCents)} | ${number(plan.monthlyCredits)} | ${members} |`,
    ];
  });
  if (rows.length === 0) throw new Error("plans.json has no plan with a price");
  return rows.join("\n");
}

/** The values for the {{…}} in the texts. Prices come from the generated plan data. */
export function legalFacts(company = COMPANY): Record<string, string> {
  return {
    company: company.name,
    address: company.address,
    email: company.email,
    organisation_number: company.organisationNumber || "(not filled in yet)",
    version: VERSION,
    liability_floor: LIABILITY_FLOOR,
    trial_days: number(plans.trialDays),
    trial_credits: number(plans.trialGrantCredits),
    plan_rows: planRows(),
    pack_credits: number(plans.creditPack.credits),
    pack_price: dollars(plans.creditPack.priceCents),
  };
}

export function legalSource(page: LegalPage): string {
  return readFileSync(fileURLToPath(new URL(`./${page}.md`, import.meta.url)), "utf8");
}

export function fillFacts(text: string, facts: Record<string, string>): string {
  return text.replace(/\{\{(\w+)\}\}/g, (_, key: string) => {
    if (!(key in facts)) throw new Error(`legal page: no value for {{${key}}}`);
    return facts[key];
  });
}

/** A heading of the texts: `Title {#id}`. */
const HEADING = /^(.*?)\s*\{#([\w-]+)\}$/;

function heading(tag: "h2" | "h3") {
  return ({ children }: { children?: ReactNode }) => {
    // A heading of the texts is plain text, so its child is one string.
    const match = typeof children === "string" ? HEADING.exec(children) : null;
    if (!match) throw new Error("legal page: a heading has markup in it or no {#id}");
    return createElement(tag, { id: match[2] }, match[1]);
  };
}

function components(base: string): Components {
  return {
    h2: heading("h2"),
    h3: heading("h3"),
    // "/terms" in a text is the page of this build, also under a preview's path.
    a: ({ href = "", children }) =>
      createElement("a", { href: href.replace(/^\/(?!\/)/, base) }, children),
    // A wide table scrolls by itself on a phone. A focusable region, so that it
    // also scrolls with the keyboard.
    table: ({ children }) =>
      createElement(
        "div",
        { className: "legal-table", role: "region", "aria-label": "Table", tabIndex: 0 },
        createElement("table", null, children),
      ),
    // Markdown has no table without a head row. An empty one stays out.
    thead: ({ node, children }) =>
      JSON.stringify(node).includes('"type":"text"')
        ? createElement("thead", null, children)
        : null,
  };
}

/** The table of contents: the sections of the second level. */
function contents(text: string): ReactNode {
  const items = text
    .split("\n")
    .filter((line) => line.startsWith("## "))
    .map((line) => HEADING.exec(line.slice(3)))
    .filter((match) => match !== null);
  return createElement(
    "nav",
    { className: "legal-contents", "aria-label": "Contents" },
    createElement(
      "ul",
      null,
      items.map(([, title, id]) =>
        createElement("li", { key: id }, createElement("a", { href: `#${id}` }, title)),
      ),
    ),
  );
}

/** The article of a page as HTML. `base` is the path of the site, with a slash at its end. */
export function renderLegalPage(page: LegalPage, base: string, company = COMPANY): string {
  const text = fillFacts(legalSource(page), legalFacts(company));
  // The contents go between the introduction and the first section.
  const start = text.indexOf("\n## ");
  const markdown = (children: string) =>
    createElement(Markdown, { remarkPlugins: [remarkGfm], components: components(base), children });
  return renderToStaticMarkup(
    createElement(
      "article",
      { className: "legal" },
      company.organisationNumber
        ? null
        : createElement(
            "p",
            { className: "legal-draft", role: "note" },
            "This is a draft. It is not in force.",
          ),
      markdown(text.slice(0, start)),
      contents(text),
      markdown(text.slice(start)),
    ),
  );
}
