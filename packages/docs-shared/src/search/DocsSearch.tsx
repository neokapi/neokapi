import { useMemo } from "react";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import { usePluginData } from "@docusaurus/useGlobalData";
import Search, { type DocsSearchLabels } from "./Search";
import { type IndexData, searchIndex } from "./searchIndex";

export { openDocsSearch } from "./Search";
export type { DocsSearchLabels } from "./Search";

/**
 * The search of a docs site: a button for the menu, and the window it opens. It
 * reads the index that ./plugin.mjs writes into the build.
 */
export default function DocsSearch({ labels }: { labels: DocsSearchLabels }) {
  const { siteConfig } = useDocusaurusContext();
  const data = usePluginData("docs-search") as IndexData;
  const baseUrl = siteConfig.baseUrl as string;
  const index = useMemo(() => searchIndex(data, baseUrl), [data, baseUrl]);
  return <Search labels={labels} index={index} />;
}
