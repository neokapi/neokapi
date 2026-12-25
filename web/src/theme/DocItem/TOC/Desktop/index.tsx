import React, { type ReactNode } from "react";
import Link from "@docusaurus/Link";
import { useLocation } from "@docusaurus/router";
import {
  isActiveSidebarItem,
  useDoc,
  useDocsSidebar,
} from "@docusaurus/plugin-content-docs/client";
import DocItemTOCDesktop from "@theme-original/DocItem/TOC/Desktop";
import TOC from "@theme/TOC";
import { DecisionLinks, decisionPages } from "@neokapi/docs-shared";

// On an architecture decision, the implementation pages stand under the table
// of contents; on one of those pages, its decision and the pages beside it.
export default function DocItemTOCDesktopWrapper(): ReactNode {
  const { toc, frontMatter } = useDoc();
  const sidebar = useDocsSidebar();
  const { pathname } = useLocation();
  const isHere = (href: string) => isActiveSidebarItem({ type: "link", label: "", href }, pathname);
  const pages =
    sidebar?.name === "architectureSidebar" ? decisionPages(sidebar.items, isHere) : undefined;
  if (!pages) return <DocItemTOCDesktop />;
  return (
    <div className="decision-column">
      <TOC
        // The closing section lists the same pages.
        toc={toc.filter((heading) => heading.id !== "implementation-notes")}
        minHeadingLevel={frontMatter.toc_min_heading_level}
        maxHeadingLevel={frontMatter.toc_max_heading_level}
        className="theme-doc-toc-desktop"
      />
      <DecisionLinks pages={pages} isHere={isHere} title="Implementation notes" link={Link} />
    </div>
  );
}
