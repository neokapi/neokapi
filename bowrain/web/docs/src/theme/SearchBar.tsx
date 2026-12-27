import React from "react";
import { translate } from "@docusaurus/Translate";
import { DocsSearch } from "@neokapi/docs-shared";

/** The search in the menu. The theme leaves this component empty for a site to fill. */
export default function SearchBar(): React.ReactElement {
  return (
    <DocsSearch
      labels={{
        search: translate({ id: "docsSearch.search", message: "Search" }),
        placeholder: translate({ id: "docsSearch.placeholder", message: "Search the docs" }),
        close: translate({ id: "docsSearch.close", message: "Close" }),
        nothing: translate({
          id: "docsSearch.nothing",
          message: "No page has these words. Try fewer or other words.",
        }),
        unavailable: translate({
          id: "docsSearch.unavailable",
          message: "The search did not load. Reload the page to try again.",
        }),
      }}
    />
  );
}
