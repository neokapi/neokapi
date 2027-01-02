import {
  Body,
  Button,
  Container,
  Head,
  Heading,
  Hr,
  Html,
  Link,
  Preview,
  Section,
  Text,
} from "@react-email/components";
import * as React from "react";
import type { Condition } from "./condition";
import {
  main,
  container,
  header,
  logoText,
  tagline,
  card,
  paragraph,
  btn,
  btnWrapper,
  hr,
  fallback,
  link,
  footer,
  footerText,
} from "./theme";

interface TrialEndingEmailProps {
  /** Human-readable name of the workspace in its trial. */
  workspaceName: string;
  /** The day the trial ends. */
  endDate: string;
  /** The price of the plan for a month, with its currency. */
  price: string;
  /** The name of the plan that the owner can subscribe to. */
  plan: string;
  /** The plan has no limit on the members of the workspace. */
  noMemberLimit: boolean;
  /** When the sentence about the members is in the email. */
  condition?: Condition;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
}

/**
 * The email that the owner of a workspace gets a few days before its trial ends.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const TrialEndingEmail = ({
  workspaceName,
  endDate,
  price,
  plan,
  noMemberLimit,
  condition,
  billingURL,
}: TrialEndingEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>After the trial, your workspace is read-only until you subscribe</Preview>
    <Body style={main}>
      <Container style={container}>
        {/* ── Header ─────────────────────────────────── */}
        <Section style={header}>
          <Text style={logoText}>Bowrain</Text>
          <Text style={tagline}>Your content, in context.</Text>
        </Section>

        {/* ── Body ───────────────────────────────────── */}
        <Section style={card}>
          <Heading as="h1" style={h1}>
            Your trial ends on {endDate}
          </Heading>

          <Text style={paragraph}>
            After that, the workspace <strong>{workspaceName}</strong> is read-only until you
            subscribe. You and your team can still read, search, download and export everything.
            Nothing is deleted.
          </Text>

          <Text style={paragraph}>
            {plan} costs <strong>{price}</strong> per month for the workspace, plus VAT where it
            applies.
          </Text>

          {condition?.start}
          {noMemberLimit && <Text style={paragraph}>Everybody in the workspace is included.</Text>}
          {condition?.end}

          <Section style={btnWrapper}>
            <Button href={billingURL} style={btn}>
              Open Billing
            </Button>
          </Section>

          <Hr style={hr} />

          <Text style={fallback}>
            Button not working? Copy and paste this link into your browser:
          </Text>
          <Link href={billingURL} style={link}>
            {billingURL}
          </Link>
        </Section>

        {/* ── Footer ─────────────────────────────────── */}
        <Section style={footer}>
          <Text style={footerText}>© Bowrain. All rights reserved.</Text>
          <Text style={footerText}>You received this email because you own this workspace.</Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default TrialEndingEmail;

// ── Local styles (trial-ending-specific) ─────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
