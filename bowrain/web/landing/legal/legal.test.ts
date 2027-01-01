import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vite-plus/test";
import plans from "../src/generated/plans.json" with { type: "json" };
import { COMPANY, VERSION } from "./company.ts";
import { LEGAL_PAGES, fillFacts, legalSource, renderLegalPage } from "./render.ts";
import { publishingProblem } from "./vite-plugin.ts";

const BASE = "/preview/";
const registered = { ...COMPANY, organisationNumber: "000 000 000" };
const html = Object.fromEntries(LEGAL_PAGES.map((p) => [p, renderLegalPage(p, BASE, registered)]));
const links = (page: string) => [...html[page].matchAll(/href="([^"]*)"/g)].map((m) => m[1]);

describe.each(LEGAL_PAGES)("%s", (page) => {
  it("has a value for each fact, and an id for each heading", () => {
    expect(html[page]).not.toMatch(/\{\{|\{#/);
    expect(html[page]).toContain(registered.organisationNumber);
    expect(html[page]).toContain(COMPANY.address);
  });

  it("links to sections that exist, on both pages", () => {
    const own = links(page).filter((href) => href.startsWith("#") || href.startsWith(BASE));
    expect(own.length).toBeGreaterThan(10);
    for (const href of own) {
      const [path, id] = href.split("#");
      const target = path ? path.slice(BASE.length) : page;
      expect(Object.keys(html)).toContain(target);
      if (id) expect(html[target], href).toContain(`id="${id}"`);
    }
  });

  it("links to pages and headings that exist in the documentation", () => {
    const docs = links(page).filter((href) => href.startsWith("https://bowrain.cloud/docs/"));
    expect(docs.length).toBeGreaterThan(0);
    for (const href of docs) {
      const { pathname, hash } = new URL(href);
      const file = [".md", ".mdx"]
        .map((ext) =>
          fileURLToPath(new URL(`../../docs/docs${pathname.slice(5)}${ext}`, import.meta.url)),
        )
        .find((candidate) => existsSync(candidate));
      expect(file, href).toBeDefined();
      if (hash) expect(readFileSync(file!, "utf8"), href).toContain(`{${hash}}`);
    }
  });

  it("is a draft until the organisation number is there", () => {
    expect(html[page]).not.toContain("This is a draft");
    const draft = renderLegalPage(page, BASE, { ...COMPANY, organisationNumber: "" });
    expect(draft).toContain("This is a draft");
  });
});

describe("publishing", () => {
  it("needs the organisation number", () => {
    expect(publishingProblem({ ...COMPANY, organisationNumber: "" })).toContain("company.ts");
    expect(publishingProblem(registered)).toBeUndefined();
  });

  it("rejects a text with a fact that has no value", () => {
    expect(() => fillFacts("{{unknown}}", {})).toThrow("unknown");
  });
});

describe("the terms", () => {
  it("have the version that the server records when somebody accepts them", () => {
    const server = readFileSync(
      fileURLToPath(new URL("../../../server/terms.go", import.meta.url)),
      "utf8",
    );
    expect(server).toContain(`"${VERSION}"`);
  });

  it("take the prices from the plan data", () => {
    expect(legalSource("terms")).not.toMatch(/\$\d/);
    const sold = plans.plans.filter((plan) => plan.selfServe);
    expect(sold.length).toBeGreaterThan(1);
    for (const plan of sold) {
      const credits = plan.monthlyCredits.toLocaleString("en-US");
      expect(html.terms).toContain(
        `<td>${plan.name}</td><td>$${(plan.priceCents ?? 0) / 100}</td><td>${credits}</td>`,
      );
    }
  });
});
