import type { ComponentType, ReactNode } from "react";

import type { DecisionPages, PageLink } from "./decisionPages";
import "./DecisionLinks.css";

export interface DecisionLinksProps {
  pages: DecisionPages;
  isHere: (href: string) => boolean;
  /** The heading over the implementation pages. */
  title: string;
  /** The site's link, which moves within the site without loading a page. */
  link: ComponentType<{ to: string; className?: string; children?: ReactNode }>;
}

/** The decision of a page and its implementation pages, for the right column. */
export default function DecisionLinks({ pages, isHere, title, link: Link }: DecisionLinksProps) {
  const list = (links: PageLink[]) => (
    <ul>
      {links.map(({ href, label }) => (
        <li key={href} aria-current={isHere(href) ? "page" : undefined}>
          {isHere(href) ? label : <Link to={href}>{label}</Link>}
        </li>
      ))}
    </ul>
  );
  return (
    <nav className="decision-links thin-scrollbar" aria-label={title}>
      {pages.decisions.length > 0 && (
        <>
          <p>{pages.decisions.length === 1 ? "Decision" : "Decisions"}</p>
          {list(pages.decisions)}
        </>
      )}
      <p>{title}</p>
      {list(pages.notes)}
    </nav>
  );
}
