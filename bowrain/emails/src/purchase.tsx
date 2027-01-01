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

/** What was bought. Each kind is a template of its own (scripts/templates.tsx). */
export type PurchaseKind = "trial" | "plan" | "seats" | "credit_pack";

export interface PurchaseEmailProps {
  kind: PurchaseKind;
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** The day of the purchase. */
  boughtOn: string;
  /** The seats of the subscription, or the number that was added. */
  seats: string;
  /** The credits in a pack. */
  credits: string;
  /** What was paid, with VAT and the currency. */
  amount: string;
  /** The price of a seat for a month without VAT. */
  seatPrice: string;
  /** The day of the first payment after a trial. */
  trialEnds: string;
  /** The last day for a withdrawal. */
  withdrawUntil: string;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
}

/** What was bought, in a row of the table and in the withdrawal form. */
export const Bought = ({ kind }: { kind: PurchaseKind }) => {
  switch (kind) {
    case "seats":
      return <>Bowrain Team, added seats</>;
    case "credit_pack":
      return <>Bowrain, AI credits</>;
    default:
      return <>Bowrain Team, a monthly subscription</>;
  }
};

/** The number of seats or credits, and the workspace, as rows of the table. */
export const BoughtRows = ({
  kind,
  workspaceName,
  seats,
  credits,
}: Pick<PurchaseEmailProps, "kind" | "workspaceName" | "seats" | "credits">) => (
  <>
    <Row>
      <Column style={factLabel}>Purchase</Column>
      <Column style={factValue}>
        <Bought kind={kind} />
      </Column>
    </Row>
    {kind === "credit_pack" ? (
      <Row>
        <Column style={factLabel}>Credits</Column>
        <Column style={factValue}>{credits}</Column>
      </Row>
    ) : (
      <Row>
        <Column style={factLabel}>Seats</Column>
        <Column style={factValue}>{seats}</Column>
      </Row>
    )}
    <Row>
      <Column style={factLabel}>Workspace</Column>
      <Column style={factValue}>{workspaceName}</Column>
    </Row>
  </>
);

/**
 * The email that the owner of a workspace gets after a purchase. The law requires a
 * confirmation that the customer can keep, with the seller, the price and the right to
 * withdraw, so all of it is in the text and not behind a link.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const PurchaseEmail = ({
  kind,
  workspaceName,
  boughtOn,
  seats,
  credits,
  amount,
  seatPrice,
  trialEnds,
  withdrawUntil,
  billingURL,
}: PurchaseEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Keep this email: it has the details of your purchase</Preview>
    <Body style={main}>
      <Container style={container}>
        {/* ── Header ─────────────────────────────────── */}
        <Section style={header}>
          <Text style={logoText}>Bowrain</Text>
          <Text style={tagline}>Your content, in context.</Text>
        </Section>

        {/* ── Body ───────────────────────────────────── */}
        <Section style={card}>
          {kind === "trial" && (
            <Heading as="h1" style={h1}>
              Your Team trial has started
            </Heading>
          )}
          {kind === "plan" && (
            <Heading as="h1" style={h1}>
              Your Team subscription has started
            </Heading>
          )}
          {kind === "seats" && (
            <Heading as="h1" style={h1}>
              You added seats
            </Heading>
          )}
          {kind === "credit_pack" && (
            <Heading as="h1" style={h1}>
              You bought AI credits
            </Heading>
          )}

          <Section style={facts}>
            <BoughtRows kind={kind} workspaceName={workspaceName} seats={seats} credits={credits} />
            <Row>
              <Column style={factLabel}>Date</Column>
              <Column style={factValue}>{boughtOn}</Column>
            </Row>
            {kind === "trial" ? (
              <>
                <Row>
                  <Column style={factLabel}>Paid today</Column>
                  <Column style={factValue}>Nothing</Column>
                </Row>
                <Row>
                  <Column style={factLabel}>First payment</Column>
                  <Column style={factValue}>{trialEnds}</Column>
                </Row>
              </>
            ) : (
              <Row>
                <Column style={factLabel}>Paid, with VAT</Column>
                <Column style={factValue}>{amount}</Column>
              </Row>
            )}
          </Section>

          {kind === "credit_pack" ? (
            <Text style={paragraph}>This is a single payment. The credits do not expire.</Text>
          ) : (
            <Text style={paragraph}>
              Each seat costs <strong>{seatPrice}</strong> per month, plus VAT where it applies. The
              subscription renews each month until you cancel it. You can cancel at any time under
              Billing.
            </Text>
          )}

          <Section style={btnWrapper}>
            <Button href={billingURL} style={btn}>
              Open Billing
            </Button>
          </Section>

          <Hr style={hr} />

          <Heading as="h2" style={h2}>
            Your right to withdraw
          </Heading>
          {kind === "trial" ? (
            <Text style={small}>
              You can withdraw until the end of <strong>{withdrawUntil}</strong>, without a reason.
              When the first payment is made, you get another 14 days from that day.
            </Text>
          ) : (
            <Text style={small}>
              You can withdraw until the end of <strong>{withdrawUntil}</strong>, without a reason.
              You asked us to start right away, so the price of the credits that you have used is
              taken off the money that you get back.
            </Text>
          )}
          {kind === "trial" || kind === "plan" ? (
            <Text style={small}>
              Open Billing and select <strong>Withdraw from contract</strong>, or send us an email.
              You can use this form, but you do not have to:
            </Text>
          ) : (
            <Text style={small}>
              Open Billing and select <strong>Withdraw from purchase</strong>, or send us an email.
              You can use this form, but you do not have to:
            </Text>
          )}
          <Section style={form}>
            <Text style={small}>
              To {SELLER.company}, {SELLER.address}, {SELLER.email}:
            </Text>
            <Text style={small}>I hereby withdraw from my contract for the following service:</Text>
            <Text style={small}>
              <Bought kind={kind} />
            </Text>
            <Text style={small}>Ordered on: {boughtOn}</Text>
            <Text style={small}>Name and address of the customer:</Text>
            <Text style={small}>Name of the workspace: {workspaceName}</Text>
            <Text style={small}>Date:</Text>
          </Section>

          <Heading as="h2" style={h2}>
            The seller
          </Heading>
          <Text style={small}>
            {SELLER.company}, organisation number {SELLER.organisationNumber}, {SELLER.address}.
            Email: <Link href={`mailto:${SELLER.email}`}>{SELLER.email}</Link>.
          </Text>
          <Text style={small}>
            Link, a company of Stripe, takes the payment for us and sends the receipts. A receipt
            has the amount in the currency that you paid in.
          </Text>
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

export default PurchaseEmail;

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

const form: React.CSSProperties = {
  borderLeft: "3px solid #e2e8f0",
  padding: "4px 0 4px 16px",
};
