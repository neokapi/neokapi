import React from "react";
import Link from "@docusaurus/Link";
import Heading from "@theme/Heading";
import { openDocsSearch } from "@neokapi/docs-shared";

/** The page for an address that leads nowhere. */
export default function NotFoundContent(): React.ReactElement {
  return (
    <main className="container margin-vert--xl">
      <div className="row">
        <div className="col col--6 col--offset-3">
          <Heading as="h1">There is no page at this address</Heading>
          <p>The page may have moved, or the link is old. Search for it, or start here:</p>
          <ul>
            <li>
              <Link to="/kapi/overview">Start with kapi</Link>
            </li>
            <li>
              <Link to="/kapi/get-started/installation">Install kapi</Link>
            </li>
            <li>
              <Link to="/framework/architecture">The neokapi framework</Link>
            </li>
            <li>
              <Link to="/">Front page</Link>
            </li>
          </ul>
          <button type="button" className="button button--primary" onClick={openDocsSearch}>
            Search the docs
          </button>
        </div>
      </div>
    </main>
  );
}
