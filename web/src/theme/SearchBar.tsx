import React from "react";
import { DocsSearch } from "@neokapi/docs-shared";
import { t } from "@neokapi/i18n-react/runtime";

/** The search in the menu. The theme leaves this component empty for a site to fill. */
export default function SearchBar(): React.ReactElement {
  return (
    <DocsSearch
      labels={{
        search: t("Search"),
        placeholder: t("Search the docs"),
        close: t("Close"),
        nothing: t("No page has these words. Try fewer or other words."),
        unavailable: t("The search did not load. Reload the page to try again."),
      }}
    />
  );
}
