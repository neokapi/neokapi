/**
 * templates.tsx — renders every React Email template to HTML with Go
 * text/template tokens as prop values (e.g. "{{.WorkspaceName}}"). React
 * Email outputs these literally because { and } are not HTML-special
 * characters; at runtime the Go mailer calls text/template.Execute() to
 * fill in the real values.
 *
 * This module is the single source of truth for the template list. It is
 * consumed two ways by scripts/render.ts:
 *
 *  - imported directly (via tsx) for the English render, and
 *  - bundled per target locale with esbuild + the @neokapi/i18n-react
 *    esbuild plugin in inline mode, which bakes the locale's compiled
 *    catalog (translations/<locale>.json) into the JSX before rendering.
 */

import { render } from "@react-email/render";
import InviteEmail from "../src/invite.js";
import CreditsWarningEmail from "../src/credits-warning.js";
import CreditsExhaustedEmail from "../src/credits-exhausted.js";
import PaymentFailedEmail from "../src/payment-failed.js";
import SubscriptionChangedEmail from "../src/subscription-changed.js";
import TrialEndingEmail from "../src/trial-ending.js";
import NotificationEmail from "../src/notification.js";
import DigestEmail from "../src/digest.js";
import EmailChangeVerifyEmail from "../src/email-change-verify.js";
import ReviewRequestEmail from "../src/review-request.js";
import JobFailedEmail from "../src/job-failed.js";
import JobFailuresEmail from "../src/job-failures.js";
import TaskAssignedEmail from "../src/task-assigned.js";
import ProjectClaimEmail from "../src/project-claim.js";
import WelcomeEmail from "../src/welcome.js";

/** Renders every template; returns file name (sans .html) → HTML. */
export async function renderTemplates(): Promise<Record<string, string>> {
  const out: Record<string, string> = {};

  out["invite"] = await render(
    InviteEmail({
      workspaceName: "{{.WorkspaceName}}",
      role: "{{.Role}}",
      joinURL: "{{.JoinURL}}",
    }),
    { pretty: false },
  );

  out["credits-warning"] = await render(
    CreditsWarningEmail({
      workspaceName: "{{.WorkspaceName}}",
      usedCredits: "{{.UsedCredits}}",
      totalCredits: "{{.TotalCredits}}",
      usagePercent: "{{.UsagePercent}}",
      resetDate: "{{.ResetDate}}",
      upgradeURL: "{{.UpgradeURL}}",
    }),
    { pretty: false },
  );

  out["credits-exhausted"] = await render(
    CreditsExhaustedEmail({
      workspaceName: "{{.WorkspaceName}}",
      resetDate: "{{.ResetDate}}",
      upgradeURL: "{{.UpgradeURL}}",
      buyCreditsURL: "{{.BuyCreditsURL}}",
    }),
    { pretty: false },
  );

  out["payment-failed"] = await render(
    PaymentFailedEmail({
      workspaceName: "{{.WorkspaceName}}",
      invoiceAmount: "{{.InvoiceAmount}}",
      currency: "{{.Currency}}",
      updatePaymentURL: "{{.UpdatePaymentURL}}",
    }),
    { pretty: false },
  );

  out["subscription-changed"] = await render(
    SubscriptionChangedEmail({
      workspaceName: "{{.WorkspaceName}}",
      planName: "{{.PlanName}}",
      status: "{{.Status}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  out["notification"] = await render(
    NotificationEmail({
      title: "{{.Title}}",
      body: "{{.Body}}",
      category: "{{.Category}}",
      priority: "{{.Priority}}",
      actionURL: "{{.ActionURL}}",
      actionLabel: "{{.ActionLabel}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  // The same email for a notification that has nothing to open.
  out["notification-plain"] = await render(
    NotificationEmail({
      title: "{{.Title}}",
      body: "{{.Body}}",
      category: "{{.Category}}",
      priority: "{{.Priority}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  // The digest template uses Go range/if blocks for dynamic content.
  // We render a single-item placeholder; the Go mailer replaces the body
  // section with range-generated HTML at send time.
  out["digest"] = await render(
    DigestEmail({
      frequency: "{{.Frequency}}",
      totalUpdates: "{{.TotalUpdates}}",
      groups: [
        {
          category: "placeholder",
          label: "{{.GroupLabel}}",
          items: [{ title: "{{.ItemTitle}}", body: "{{.ItemBody}}" }],
        },
      ],
      settingsURL: "{{.SettingsURL}}",
      dashboardURL: "{{.DashboardURL}}",
    }),
    { pretty: false },
  );

  out["review-request"] = await render(
    ReviewRequestEmail({
      workspaceName: "{{.WorkspaceName}}",
      changeSetName: "{{.ChangeSetName}}",
      authorName: "{{.AuthorName}}",
      changeCount: "{{.ChangeCount}}",
      reviewURL: "{{.ReviewURL}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  out["job-failed"] = await render(
    JobFailedEmail({
      workspaceName: "{{.WorkspaceName}}",
      jobKind: "{{.JobKind}}",
      subject: "{{.Subject}}",
      reason: "{{.Reason}}",
      jobURL: "{{.JobURL}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  out["job-failures"] = await render(
    JobFailuresEmail({
      workspaceName: "{{.WorkspaceName}}",
      jobKind: "{{.JobKind}}",
      count: "{{.Count}}",
      reason: "{{.Reason}}",
      jobURL: "{{.JobURL}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  out["task-assigned"] = await render(
    TaskAssignedEmail({
      workspaceName: "{{.WorkspaceName}}",
      taskTitle: "{{.TaskTitle}}",
      taskDescription: "{{.TaskDescription}}",
      priority: "{{.Priority}}",
      assignerName: "{{.AssignerName}}",
      taskURL: "{{.TaskURL}}",
      settingsURL: "{{.SettingsURL}}",
    }),
    { pretty: false },
  );

  out["project-claim"] = await render(ProjectClaimEmail({ claimURL: "{{.ClaimURL}}" }), {
    pretty: false,
  });

  out["trial-ending"] = await render(
    TrialEndingEmail({
      workspaceName: "{{.WorkspaceName}}",
      endDate: "{{.EndDate}}",
      price: "{{.Price}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  out["welcome"] = await render(
    WelcomeEmail({
      workspaceName: "{{.WorkspaceName}}",
      workspaceURL: "{{.WorkspaceURL}}",
    }),
    { pretty: false },
  );

  out["email-change-verify"] = await render(
    EmailChangeVerifyEmail({
      newEmail: "{{.NewEmail}}",
      confirmURL: "{{.ConfirmURL}}",
      expiresIn: "{{.ExpiresIn}}",
    }),
    { pretty: false },
  );

  return out;
}
