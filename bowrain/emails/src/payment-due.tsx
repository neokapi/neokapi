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

interface PaymentDueEmailProps {
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
}

/**
 * The email that the buyer gets once for an invoice, when its payment has failed.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const PaymentDueEmail = ({ workspaceName, billingURL }: PaymentDueEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Your team can work as before while the payment is tried again</Preview>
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
            Your last payment did not go through
          </Heading>

          <Text style={paragraph}>
            The payment for the workspace <strong>{workspaceName}</strong> has failed. Your team can
            work as before while the payment is tried again.
          </Text>

          <Text style={paragraph}>
            The owner can pay now, or use another card, under Billing. If no payment succeeds, the
            subscription ends and the workspace becomes read-only. Nothing is deleted.
          </Text>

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
          <Text style={footerText}>
            You received this email because the invoices of this workspace go to this address.
          </Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default PaymentDueEmail;

// ── Local styles ─────────────────────────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
