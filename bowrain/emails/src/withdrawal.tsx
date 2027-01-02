import {
  Body,
  Column,
  Container,
  Head,
  Heading,
  Html,
  Link,
  Preview,
  Row,
  Section,
  Text,
} from "@react-email/components";
import * as React from "react";
import { BoughtRows, type PurchaseKind } from "./purchase";
import { WithdrawalInNorwegian, type WithdrawalInNorwegianProps } from "./norwegian";
import { SELLER } from "./seller";
import {
  main,
  container,
  header,
  logoText,
  tagline,
  card,
  paragraph,
  footer,
  footerText,
  factLabel,
  factValue,
  facts,
} from "./theme";

interface WithdrawalEmailProps {
  kind: PurchaseKind;
  /** The name of the plan. */
  plan: string;
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** The day of the purchase. */
  boughtOn: string;
  /** The credits in a pack. */
  credits: string;
  /** What the customer gets back, with VAT and the currency. */
  amount: string;
  /** The day and the time of the withdrawal. */
  withdrawnAt: string;
  /** The values of the section in Norwegian. Without it, the email has no such section. */
  norwegian?: Omit<WithdrawalInNorwegianProps, "kind">;
}

/**
 * The email that confirms a withdrawal. The law requires its content and its time.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const WithdrawalEmail = ({
  kind,
  plan,
  workspaceName,
  boughtOn,
  credits,
  amount,
  withdrawnAt,
  norwegian,
}: WithdrawalEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>You have withdrawn from your purchase</Preview>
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
            We received your withdrawal
          </Heading>

          <Text style={paragraph}>You have withdrawn from this purchase:</Text>

          <Section style={facts}>
            <BoughtRows kind={kind} plan={plan} workspaceName={workspaceName} credits={credits} />
            <Row>
              <Column style={factLabel}>Bought on</Column>
              <Column style={factValue}>{boughtOn}</Column>
            </Row>
            <Row>
              <Column style={factLabel}>Withdrawn on</Column>
              <Column style={factValue}>{withdrawnAt}</Column>
            </Row>
            {kind !== "trial" && (
              <Row>
                <Column style={factLabel}>You get back</Column>
                <Column style={factValue}>{amount}</Column>
              </Row>
            )}
          </Section>

          {(kind === "trial" || kind === "plan") && (
            <Text style={paragraph}>
              The subscription has ended, and no more payments follow. The workspace is read-only
              until you subscribe again. Nothing in it is deleted.
            </Text>
          )}
          {kind === "credit_pack" && (
            <Text style={paragraph}>What was left of the credits is removed.</Text>
          )}

          {kind !== "trial" && (
            <Text style={paragraph}>
              The amount is without the price of the credits that you had used. The money goes back
              to the card or the account that you paid with, in the currency that you paid in. This
              usually takes 5 to 10 working days.
            </Text>
          )}

          <Text style={paragraph}>
            Is something not right? Write to{" "}
            <Link href={`mailto:${SELLER.email}`}>{SELLER.email}</Link>.
          </Text>

          {norwegian && <WithdrawalInNorwegian kind={kind} {...norwegian} />}
        </Section>

        {/* ── Footer ─────────────────────────────────── */}
        <Section style={footer}>
          <Text style={footerText}>© Bowrain. All rights reserved.</Text>
          <Text style={footerText}>
            {SELLER.company}, {SELLER.address}
          </Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default WithdrawalEmail;

// ── Local styles ─────────────────────────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
