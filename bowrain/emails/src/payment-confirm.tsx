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

interface PaymentConfirmEmailProps {
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
}

/**
 * The email that the buyer gets once for an invoice, when its payment waits for a
 * confirmation at the bank. Stripe does not try such a payment again.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const PaymentConfirmEmail = ({ workspaceName, billingURL }: PaymentConfirmEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Your team can work as before in the meantime</Preview>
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
            Confirm your payment
          </Heading>

          <Text style={paragraph}>
            The payment for the workspace <strong>{workspaceName}</strong> needs your confirmation
            at your bank. It is not tried again without it.
          </Text>

          <Text style={paragraph}>
            The owner can confirm the payment, or use another card, under Billing. Your team can
            work as before in the meantime. Without a payment, the subscription ends and the
            workspace becomes read-only. Nothing is deleted.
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

export default PaymentConfirmEmail;

// ── Local styles ─────────────────────────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
