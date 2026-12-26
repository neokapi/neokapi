import type { SidebarsConfig } from "@docusaurus/plugin-content-docs";
import { DECISION_PROPS } from "../../../packages/docs-shared/src/decisionPages";

/**
 * A part of Bowrain in the Architecture menu. The pages on its code are under it
 * for their breadcrumbs, and stand beside the text (src/theme/DocItem/TOC/Desktop).
 */
const part = (label: string, id: string, implementation: string[]) => ({
  type: "category" as const,
  label,
  customProps: DECISION_PROPS,
  link: { type: "doc" as const, id },
  items: implementation,
});

// Each navbar section has its own sidebar. The browser and desktop share
// the task guides. Connecting a repository with kapi has its own section.
// Architecture lists the parts of Bowrain, each with its implementation pages
// beside it.
// Static headings use `collapsible: false`.
const sidebars: SidebarsConfig = {
  gettingStartedSidebar: [
    {
      type: "category",
      label: "Get Started",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "getting-started/introduction",
        "getting-started/the-loop",
        "getting-started/quickstart",
        "getting-started/the-context-graph",
        "getting-started/reviewing-a-large-project",
        "getting-started/installation",
        "getting-started/kapi-vs-bowrain",
      ],
    },
  ],

  usingBowrainSidebar: [
    {
      type: "category",
      label: "Overview",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/web-overview",
        "server/getting-started",
        "server/project-overview",
        "server/walkthroughs",
      ],
    },
    {
      type: "category",
      label: "Context & voice",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/context",
        "server/context-scan",
        "server/context-voice",
        "server/terminology",
      ],
    },
    {
      type: "category",
      label: "Review",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/review",
        "server/review-on-your-phone",
        "server/staying-up-to-date",
        "server/runs",
        "server/pull-request-previews",
      ],
    },
    {
      type: "category",
      label: "Workspaces & members",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/workspaces",
        "server/members-and-roles",
        "server/billing-and-credits",
      ],
    },
    {
      type: "category",
      label: "Connectors & automation",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/connectors",
        "server/connectors/wordpress",
        "server/connectors/hubspot",
        "server/connectors/figma",
        "server/connectors/github",
        "server/content-delivery",
        "server/flows",
        "server/automation",
      ],
    },
    {
      type: "category",
      label: "The editor",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/translation-editor",
        "server/collaboration",
      ],
    },
    {
      type: "category",
      label: "Content memory",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/translation-memory",
      ],
    },
    {
      type: "category",
      label: "The desktop app",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/desktop-app",
      ],
    },
    {
      type: "category",
      label: "Trust & support",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/security-and-privacy",
        "server/troubleshooting",
        "server/faq",
      ],
    },
  ],

  connectSidebar: [
    {
      type: "category",
      label: "Connect a repository",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "connect/index",
        "connect/push-and-pull",
        "connect/troubleshooting",
        "connect/kapi-yaml",
      ],
    },
    {
      type: "category",
      label: "Continuous integration",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["connect/ci", "connect/github-actions", "connect/gitlab", "connect/github-app"],
    },
    {
      type: "category",
      label: "Agents and commands",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["connect/mcp", "connect/commands"],
    },
  ],

  forDevelopersSidebar: [
    "developer/index",
    {
      type: "category",
      label: "Self-hosting",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/overview",
        "server/self-hosting",
        "server/installation",
        "server/configuration",
      ],
    },
    {
      type: "category",
      label: "Working on Bowrain",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "developer/local-development",
        "developer/release",
      ],
    },
  ],

  // What each part of Bowrain is for and what it promises. The page on how the
  // code does it stands beside it.
  architectureSidebar: [
    part("System architecture", "developer/architecture/system", ["developer/server"]),
    part("Workspace access and usage", "developer/architecture/workspace-access", ["developer/workspace-access"]),
    part("Shared context and review", "developer/architecture/context-and-review", ["developer/context-storage", "developer/review"]),
    part("Background execution", "developer/architecture/execution", ["developer/execution"]),
    part("Content and streams", "developer/architecture/content-and-streams", ["developer/content-store"]),
    part("Server runs", "developer/architecture/convergence", ["developer/convergence"]),
    part("Events and automation", "developer/architecture/events", ["developer/events"]),
    part("Connectors", "developer/architecture/connectors", ["developer/connectors"]),
    part("Content delivery", "developer/architecture/delivery", ["developer/delivery"]),
    part("One app, two shells", "developer/app-shells", ["developer/clients"]),
  ],
};

export default sidebars;
