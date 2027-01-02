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
import CreditsLowEmail from "../src/credits-low.js";
import CreditsUsedUpEmail from "../src/credits-used-up.js";
import PaymentConfirmEmail from "../src/payment-confirm.js";
import PaymentDueEmail from "../src/payment-due.js";
import PurchaseEmail, { type PurchaseKind } from "../src/purchase.js";
import SubscriptionRunningEmail from "../src/subscription-running.js";
import TrialEndingEmail from "../src/trial-ending.js";
import WithdrawalEmail from "../src/withdrawal.js";
import NotificationEmail from "../src/notification.js";
import DigestEmail from "../src/digest.js";
import EmailChangeVerifyEmail from "../src/email-change-verify.js";
import EmailChangedEmail from "../src/email-changed.js";
import ReviewRequestEmail from "../src/review-request.js";
import JobFailedEmail from "../src/job-failed.js";
import JobFailuresEmail from "../src/job-failures.js";
import TaskAssignedEmail from "../src/task-assigned.js";
import ProjectClaimEmail from "../src/project-claim.js";
import WelcomeEmail from "../src/welcome.js";

/**
 * The section in Norwegian has the same tokens as the rest of the email. Inside this
 * block they are the fields of `Norwegian`, which has the values in their Norwegian form.
 */
const condition = { start: "{{with .Norwegian}}", end: "{{end}}" };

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

  out["credits-low"] = await render(
    CreditsLowEmail({
      workspaceName: "{{.WorkspaceName}}",
      usedPercent: "{{.UsedPercent}}",
      resetDate: "{{.ResetDate}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  out["credits-used-up"] = await render(
    CreditsUsedUpEmail({
      workspaceName: "{{.WorkspaceName}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  out["payment-confirm"] = await render(
    PaymentConfirmEmail({
      workspaceName: "{{.WorkspaceName}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  out["payment-due"] = await render(
    PaymentDueEmail({
      workspaceName: "{{.WorkspaceName}}",
      billingURL: "{{.BillingURL}}",
    }),
    { pretty: false },
  );

  // A confirmation has a template for each kind of purchase.
  for (const kind of ["trial", "plan", "credit_pack"] satisfies PurchaseKind[]) {
    const name = kind.replace("_", "-");
    const bought = {
      workspaceName: "{{.WorkspaceName}}",
      boughtOn: "{{.BoughtOn}}",
      credits: "{{.Credits}}",
      amount: "{{.Amount}}",
      plan: "{{.Plan}}",
    };
    const purchase = {
      ...bought,
      price: "{{.Price}}",
      trialEnds: "{{.TrialEnds}}",
      withdrawUntil: "{{.WithdrawUntil}}",
    };
    out[`purchase-${name}`] = await render(
      PurchaseEmail({
        kind,
        ...purchase,
        billingURL: "{{.BillingURL}}",
        norwegian: { ...purchase, condition },
      }),
      { pretty: false },
    );
    const withdrawal = { ...bought, withdrawnAt: "{{.WithdrawnAt}}" };
    out[`withdrawal-${name}`] = await render(
      WithdrawalEmail({ kind, ...withdrawal, norwegian: { ...withdrawal, condition } }),
      { pretty: false },
    );
  }

  const running = {
    workspaceName: "{{.WorkspaceName}}",
    plan: "{{.Plan}}",
    price: "{{.Price}}",
    nextPayment: "{{.NextPayment}}",
  };
  out["subscription-running"] = await render(
    SubscriptionRunningEmail({
      ...running,
      billingURL: "{{.BillingURL}}",
      norwegian: { ...running, condition },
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
      plan: "{{.Plan}}",
      noMemberLimit: true,
      condition: { start: "{{if .NoMemberLimit}}", end: "{{end}}" },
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

  out["email-changed"] = await render(EmailChangedEmail({ newEmail: "{{.NewEmail}}" }), {
    pretty: false,
  });

  return out;
}
