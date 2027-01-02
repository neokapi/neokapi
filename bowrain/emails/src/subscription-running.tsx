import {
  Body,
  Button,
  Column,
  Container,
  Head,
  Heading,
  Hr,
  Html,
  Link,
  Preview,
  Row,
  Section,
  Text,
} from "@react-email/components";
import * as React from "react";
import {
  SubscriptionRunningInNorwegian,
  type SubscriptionRunningInNorwegianProps,
} from "./norwegian";
import { SELLER } from "./seller";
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
  footer,
  footerText,
  factLabel,
  factValue,
  facts,
} from "./theme";

export interface SubscriptionRunningEmailProps {
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** The name of the plan. */
  plan: string;
  /** The price of the plan for a month without VAT, with its currency. */
  price: string;
  /** The day of the next payment. */
  nextPayment: string;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
  /** The values of the section in Norwegian. Without it, the email has no such section. */
  norwegian?: SubscriptionRunningInNorwegianProps;
}

/**
 * The email that the owner of a paid workspace gets every few months. The law requires it
 * at least every six months, with how to cancel, so that is in the text and not behind a
 * link.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const SubscriptionRunningEmail = ({
  workspaceName,
  plan,
  price,
  nextPayment,
  billingURL,
  norwegian,
}: SubscriptionRunningEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>The price, the next payment and how to cancel</Preview>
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
            Your {plan} subscription is running
          </Heading>

          <Section style={facts}>
            <Row>
              <Column style={factLabel}>Workspace</Column>
              <Column style={factValue}>{workspaceName}</Column>
            </Row>
            <Row>
              <Column style={factLabel}>Price per month, plus VAT</Column>
              <Column style={factValue}>{price}</Column>
            </Row>
            <Row>
              <Column style={factLabel}>Next payment</Column>
              <Column style={factValue}>{nextPayment}</Column>
            </Row>
          </Section>

          <Text style={paragraph}>
            The subscription renews each month until you cancel it. To keep it, you do not have to
            do anything.
          </Text>

          <Heading as="h2" style={h2}>
            How to cancel
          </Heading>
          <Text style={paragraph}>
            Open Billing and select <strong>Cancel plan</strong>. You can do this at any time, and
            it costs nothing. {plan} then ends at the end of the month that you have paid for.
          </Text>

          <Section style={btnWrapper}>
            <Button href={billingURL} style={btn}>
              Open Billing
            </Button>
          </Section>

          <Hr style={hr} />

          <Heading as="h2" style={h2}>
            The seller
          </Heading>
          <Text style={small}>
            {SELLER.company}, organisation number {SELLER.organisationNumber}, {SELLER.address}.
            Email: <Link href={`mailto:${SELLER.email}`}>{SELLER.email}</Link>.
          </Text>
          <Text style={small}>
            Link, a company of Stripe, takes the payment for us and sends the receipts.
          </Text>

          {norwegian && <SubscriptionRunningInNorwegian {...norwegian} />}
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

export default SubscriptionRunningEmail;

// ── Local styles ─────────────────────────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};

const h2: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "16px",
  fontWeight: "600",
  margin: "20px 0 8px",
};

const small: React.CSSProperties = {
  color: "#475569",
  fontSize: "14px",
  lineHeight: "1.5",
  margin: "0 0 8px",
};
