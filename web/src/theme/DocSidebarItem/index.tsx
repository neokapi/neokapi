import React, { type ReactNode } from "react";
import DocSidebarItem from "@theme-original/DocSidebarItem";
import type { Props } from "@theme/DocSidebarItem";
import { isActiveSidebarItem } from "@docusaurus/plugin-content-docs/client";
import { isDecision } from "@neokapi/docs-shared";

// An architecture decision is one line in the menu. Its implementation pages
// are under it in the menu's data, for their breadcrumbs, and stand beside the
// text (theme/DocItem/TOC/Desktop). The decision is marked on those pages too.
export default function DocSidebarItemWrapper({ item, ...props }: Props): ReactNode {
  if (item.type !== "category" || !isDecision(item))
    return <DocSidebarItem item={item} {...props} />;
  const active = isActiveSidebarItem(item, props.activePath);
  return (
    <DocSidebarItem
      {...props}
      item={{ type: "link", label: item.label, href: item.href }}
      activePath={active ? item.href : props.activePath}
    />
  );
}
