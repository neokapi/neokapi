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

/** The page that shows every way into a workspace, kapi among them. */
const quickStart = {
  href: "https://bowrain.cloud/docs/quickstart",
  style: { color: "#2563eb", textDecoration: "underline" },
};

interface WelcomeEmailProps {
  /** Human-readable name of the workspace that was just created. */
  workspaceName: string;
  /** Deep link to that workspace's home. */
  workspaceURL: string;
}

/**
 * Branded welcome email for Bowrain.
 *
 * Sent once per account, when its first workspace is provisioned. The three
 * steps name the places of the app as its navigation does (`places` in
 * packages/ui), so a reader finds each one by the word in the email.
 *
 * Props are populated at build time with Go text/template tokens
 * (e.g. workspaceName = "{{.WorkspaceName}}") so the rendered HTML doubles as a
 * Go template. Every sentence stays static English JSX so the i18n pipeline can
 * extract it; only the workspace name and the URL arrive as tokens.
 */
export const WelcomeEmail = ({ workspaceName, workspaceURL }: WelcomeEmailProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Your Bowrain workspace is ready</Preview>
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
            Welcome to Bowrain
          </Heading>

          <Text style={paragraph}>
            Your workspace <strong>{workspaceName}</strong> is ready.
          </Text>

          <Text style={paragraph}>
            Bowrain puts every question, finding and translation on the page it belongs to. You
            decide once, and your team and its agents work from it.
          </Text>

          <Text style={leadIn}>Three things to do first.</Text>

          <Text style={paragraph}>
            <strong>Bring in your content.</strong> Drop a file on Home and create a project for it.
            Or connect the repository your content is in, under Connections in Settings.
          </Text>

          <Text style={paragraph}>
            <strong>Answer a question in Review.</strong> It lists what needs a person, such as a
            word somebody suggested or a translation nobody has approved yet. A word you keep
            becomes a rule, and you find it under Context.
          </Text>

          <Text style={paragraph}>
            <strong>Read it in its document.</strong> Review shows a word or a translation in the
            document it is in. Below a translation are the rules that apply to it. All your files
            are under Content.
          </Text>

          <Section style={btnWrapper}>
            <Button href={workspaceURL} style={btn}>
              Open your workspace
            </Button>
          </Section>

          <Text style={paragraph}>
            Do you work in a repository, or with an AI assistant? The kapi command line tool gives
            both the same rules. The <Link {...quickStart}>quick start</Link> shows how to connect
            it.
          </Text>

          <Hr style={hr} />

          <Text style={fallback}>
            Button not working? Copy and paste this link into your browser:
          </Text>
          <Link href={workspaceURL} style={link}>
            {workspaceURL}
          </Link>
        </Section>

        {/* ── Footer ─────────────────────────────────── */}
        <Section style={footer}>
          <Text style={footerText}>© Bowrain. All rights reserved.</Text>
          <Text style={footerText}>
            You received this once, because a Bowrain workspace was created for this address.
          </Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default WelcomeEmail;

// ── Local styles (welcome-specific) ──────────────────────────────────────────

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};

// Introduces the three steps: same size as the body, set apart by weight and by
// the space above it, so the list reads as a list without becoming a heading.
const leadIn: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "16px",
  fontWeight: "600",
  lineHeight: "1.6",
  margin: "28px 0 16px",
};
