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

interface CreditsLowEmailProps {
  /** Human-readable name of the workspace. */
  workspaceName: string;
  /** The part of the monthly credits that is used, in percent, without the sign. */
  usedPercent: string;
  /** The day the workspace gets new credits. */
  resetDate: string;
  /** Deep link to the Billing page of the workspace. */
  billingURL: string;
}

/**
 * The email that the owner gets once a month, when most of the monthly credits are
 * used.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it.
 */
export const CreditsLowEmail = ({
  workspaceName,
  usedPercent,
  resetDate,
  billingURL,
}: CreditsLowEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>{usedPercent}% of the AI credits for this month are used</Preview>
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
            Your AI credits are running low
          </Heading>

          <Text style={paragraph}>
            The workspace <strong>{workspaceName}</strong> has used <strong>{usedPercent}%</strong>{" "}
            of its AI credits for this month. It gets new ones on <strong>{resetDate}</strong>.
          </Text>

          <Text style={paragraph}>
            When the credits are used up, AI work pauses and everything else continues.
          </Text>

          <Text style={paragraph}>
            With your own AI provider, under Connections in Settings, drafting and work with terms
            use no credits.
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
          <Text style={footerText}>You received this email because you own this workspace.</Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default CreditsLowEmail;

// ── Local styles ─────────────────────────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
