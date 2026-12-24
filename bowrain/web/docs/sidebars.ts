import type { SidebarsConfig } from "@docusaurus/plugin-content-docs";

// Each navbar section has its own sidebar. The browser and desktop share
// the task guides. Connecting a repository with kapi has its own section.
// The developer sidebar separates architecture from implementation.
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
        "server/publish-on-brand",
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
      items: ["connect/index", "connect/push-and-pull"],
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
      label: "Architecture",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "developer/architecture/system",
        "developer/architecture/workspace-access",
        "developer/architecture/context-and-review",
        "developer/architecture/execution",
        "developer/architecture/content-and-streams",
        "developer/architecture/convergence",
        "developer/architecture/events",
        "developer/architecture/connectors",
        "developer/architecture/delivery",
        "developer/app-shells",
      ],
    },
    {
      type: "category",
      label: "Implementation",
      collapsible: false,
      className: "sidebar-section-heading",
      items: [
        "developer/server",
        "developer/workspace-access",
        "developer/context-storage",
        "developer/review",
        "developer/execution",
        "developer/clients",
        "developer/content-store",
        "developer/convergence",
        "developer/events",
        "developer/connectors",
        "developer/delivery",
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
};

export default sidebars;
