import React, { type ReactNode } from "react";
import Link from "@docusaurus/Link";
import { useDocsSidebar, useSidebarBreadcrumbs } from "@docusaurus/plugin-content-docs/client";
import type { PropSidebarItem } from "@docusaurus/plugin-content-docs";

import styles from "./styles.module.css";

type PageLink = Extract<PropSidebarItem, { type: "link" }>;

/** On an architecture decision, links to the implementation notes under it. */
export default function DecisionNotes(): ReactNode {
  const sidebar = useDocsSidebar();
  // The last crumb is the menu entry of this page.
  const here = useSidebarBreadcrumbs()?.at(-1);
  if (sidebar?.name !== "architectureSidebar" || here?.type !== "category") return null;
  const notes = here.items.filter((item): item is PageLink => item.type === "link");
  if (notes.length === 0) return null;
  return (
    <nav className={styles.notes} aria-label="Implementation notes">
      <span className={styles.label}>Implementation notes</span>
      <ul className={styles.list}>
        {notes.map((note) => (
          <li key={note.href}>
            <Link to={note.href}>{note.label}</Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}
