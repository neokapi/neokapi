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

// Each navbar section has its own sidebar, and each section has one reader: a
// newcomer, somebody who works in the app, somebody who sets up a workspace,
// somebody who connects content, somebody who runs a server, or a developer.
// Architecture lists the parts of Bowrain, each with its implementation pages
// beside it.
// Static headings use `collapsible: false`.
const sidebars: SidebarsConfig = {
  gettingStartedSidebar: [
    {
      type: "category",
      label: "Get started",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "getting-started/introduction",
        "getting-started/quickstart",
        "getting-started/finding-your-way",
        "getting-started/the-loop",
        "getting-started/installation",
        "getting-started/kapi-vs-bowrain",
      ],
    },
  ],

  // For everybody who works in the app.
  workSidebar: [
    {
      type: "category",
      label: "Work in Bowrain",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/review",
        "server/review-on-your-phone",
        "server/documents",
        "server/translation-editor",
        "server/runs",
        "server/notifications",
        "server/desktop-app",
      ],
    },
    {
      type: "category",
      label: "Help",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["server/troubleshooting", "server/faq"],
    },
  ],

  // For the people who set up a workspace: its words, its rules and its members.
  manageSidebar: [
    {
      type: "category",
      label: "Words and voice",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/context",
        "server/context-scan",
        "server/context-voice",
        "server/terminology",
        "server/changes",
        "server/translation-memory",
        "getting-started/the-context-graph",
      ],
    },
    {
      type: "category",
      label: "Drafting and review",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "getting-started/reviewing-a-large-project",
        "server/review-rules",
        "server/staying-up-to-date",
      ],
    },
    {
      type: "category",
      label: "Workspace",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/workspaces",
        "server/members-and-roles",
        "server/permissions",
        "server/billing-and-credits",
        "server/security-and-privacy",
      ],
    },
  ],

  // Where content comes from and goes to.
  connectSidebar: [
    {
      type: "category",
      label: "Tools and websites",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/connectors",
        "server/connectors/github",
        "server/connectors/wordpress",
        "server/connectors/hubspot",
        "server/connectors/figma",
      ],
    },
    {
      type: "category",
      label: "A repository",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "connect/index",
        "connect/push-and-pull",
        "connect/kapi-yaml",
        "connect/troubleshooting",
      ],
    },
    {
      type: "category",
      label: "Pull requests and pipelines",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/pull-request-previews",
        "connect/github-app",
        "connect/ci",
        "connect/github-actions",
        "connect/gitlab",
      ],
    },
    {
      type: "category",
      label: "Agents and commands",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["connect/mcp", "connect/commands"],
    },
    {
      type: "category",
      label: "Automation and delivery",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["server/automation", "server/content-delivery"],
    },
  ],

  selfHostingSidebar: [
    {
      type: "category",
      label: "Self-hosting",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "server/overview",
        "server/self-hosting",
        "server/backup-and-update",
        "server/your-own-github-app",
        "server/configuration",
      ],
    },
  ],

  forDevelopersSidebar: [
    "developer/index",
    "developer/server",
    {
      type: "category",
      label: "Working on Bowrain",
      collapsible: false,
      className: "sidebar-section-heading",
      items: ["developer/local-development"],
    },
  ],

  // What each part of Bowrain is for and what it promises. The page on how the
  // code does it stands beside it.
  architectureSidebar: [
    part("System architecture", "developer/architecture/system", []),
    part("Workspace access and usage", "developer/architecture/workspace-access", ["developer/workspace-access"]),
    part("Shared context and review", "developer/architecture/context-and-review", ["developer/context-storage", "developer/review"]),
    part("Background execution", "developer/architecture/execution", ["developer/execution"]),
    part("Content and streams", "developer/architecture/content-and-streams", ["developer/content-store", "developer/changes"]),
    part("Server runs", "developer/architecture/convergence", ["developer/convergence"]),
    part("Events and automation", "developer/architecture/events", ["developer/events"]),
    part("Connectors", "developer/architecture/connectors", ["developer/connectors"]),
    part("Content delivery", "developer/architecture/delivery", ["developer/delivery"]),
    part("One app, two shells", "developer/app-shells", ["developer/clients"]),
  ],
};

export default sidebars;
