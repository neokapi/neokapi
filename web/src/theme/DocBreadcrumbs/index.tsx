import React, { type ReactNode } from "react";
import DocBreadcrumbs from "@theme-original/DocBreadcrumbs";
import DecisionNotes from "@site/src/components/DecisionNotes";

// Wrapped to say, at the top of an architecture decision, which implementation
// notes belong to it. A note needs nothing: its breadcrumb holds its decision.
export default function DocBreadcrumbsWrapper(): ReactNode {
  return (
    <>
      <DocBreadcrumbs />
      <DecisionNotes />
    </>
  );
}
