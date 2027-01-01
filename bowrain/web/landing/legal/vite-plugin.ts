import type { PluginOption } from "vite-plus";
import { COMPANY } from "./company.ts";
import { LEGAL_PAGES, renderLegalPage } from "./render.ts";

/** Why the pages cannot be published, or nothing. */
export function publishingProblem(company = COMPANY): string | undefined {
  if (company.organisationNumber) return undefined;
  return (
    "The legal pages have no organisation number, which the law requires. " +
    "Enter it in bowrain/web/landing/legal/company.ts."
  );
}

/**
 * Puts the text of terms.md and privacy.md into terms.html and privacy.html, so
 * that a page has its text without a script. The build for bowrain.cloud (the
 * one at "/") stops while publishingProblem() has an answer. A preview shows
 * the page with the note that it is a draft.
 */
export function legalPages({ base }: { base: string }): PluginOption {
  return {
    name: "landing-legal-pages",
    configResolved(config) {
      const problem = publishingProblem();
      if (config.command === "build" && base === "/" && problem) throw new Error(problem);
    },
    transformIndexHtml(html, { path }) {
      const page = LEGAL_PAGES.find((name) => path.endsWith(`/${name}.html`));
      if (!page) return html;
      const out = html.replace("<!-- legal text -->", () => renderLegalPage(page, base));
      return publishingProblem()
        ? out.replace("</head>", '  <meta name="robots" content="noindex" />\n  </head>')
        : out;
    },
  };
}
