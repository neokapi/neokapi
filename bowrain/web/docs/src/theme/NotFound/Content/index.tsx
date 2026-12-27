import React from "react";
import Link from "@docusaurus/Link";
import Translate from "@docusaurus/Translate";
import Heading from "@theme/Heading";
import { openDocsSearch } from "@neokapi/docs-shared";

/** The page for an address that leads nowhere. */
export default function NotFoundContent(): React.ReactElement {
  return (
    <main className="container margin-vert--xl">
      <div className="row">
        <div className="col col--6 col--offset-3">
          <Heading as="h1">
            <Translate id="docsNotFound.title">There is no page at this address</Translate>
          </Heading>
          <p>
            <Translate id="docsNotFound.lead">
              The page may have moved, or the link is old. Search for it, or start here:
            </Translate>
          </p>
          <ul>
            <li>
              <Link to="/">
                <Translate id="docsNotFound.overview">Overview of the docs</Translate>
              </Link>
            </li>
            <li>
              <Link to="/quickstart">
                <Translate id="docsNotFound.quickstart">Quick start</Translate>
              </Link>
            </li>
            <li>
              <Link to="/server/review">
                <Translate id="docsNotFound.review">Review translations</Translate>
              </Link>
            </li>
          </ul>
          <button type="button" className="button button--primary" onClick={openDocsSearch}>
            <Translate id="docsNotFound.search">Search the docs</Translate>
          </button>
        </div>
      </div>
    </main>
  );
}
