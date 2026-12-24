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

interface ProjectClaimEmailProps {
  /** Page that makes the reader the owner of the project. */
  claimURL: string;
}

/**
 * Branded email for a project made without an account, with the link that gives
 * the project to whoever opens it.
 *
 * Whoever made the project typed the address, so the email names nothing they
 * wrote: neither the project nor a workspace. The mailer package fills in the
 * link at send time.
 */
export const ProjectClaimEmail = ({ claimURL }: ProjectClaimEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Sign in to make the project yours</Preview>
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
            Your project is ready
          </Heading>

          <Text style={paragraph}>
            You made a project on Bowrain without an account. Open it and sign in to make it yours,
            or create an account there. The project then moves to your workspace.
          </Text>

          <Text style={paragraph}>
            The link works for seven days. Anyone who has it can take the project, so keep it to
            yourself.
          </Text>

          <Section style={btnWrapper}>
            <Button href={claimURL} style={btn}>
              Open the project
            </Button>
          </Section>

          <Hr style={hr} />

          <Text style={fallback}>
            Button not working? Copy and paste this link into your browser:
          </Text>
          <Link href={claimURL} style={link}>
            {claimURL}
          </Link>
        </Section>

        {/* ── Footer ─────────────────────────────────── */}
        <Section style={footer}>
          <Text style={footerText}>© Bowrain. All rights reserved.</Text>
          <Text style={footerText}>
            If you didn&apos;t make a project on Bowrain, you can ignore this email.
          </Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default ProjectClaimEmail;

// ── Local styles (project-claim-specific) ───────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
