import {
  Body,
  Container,
  Head,
  Heading,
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
  link,
  footer,
  footerText,
} from "./theme";

interface EmailChangedProps {
  /** The address that the account has now, partly hidden. */
  newEmail: string;
}

/**
 * The notice to the address that an account had until now. It has no link to sign in,
 * because this address no longer does that.
 */
export const EmailChangedEmail = ({ newEmail }: EmailChangedProps) => (
  <Html lang="en" dir="ltr">
    <Head />
    <Preview>Your Bowrain account now has the address {newEmail}</Preview>
    <Body style={main}>
      <Container style={container}>
        <Section style={header}>
          <Text style={logoText}>Bowrain</Text>
          <Text style={tagline}>Your content, in context.</Text>
        </Section>

        <Section style={card}>
          <Heading as="h1" style={h1}>
            Your email address has changed
          </Heading>

          <Text style={paragraph}>
            Your Bowrain account now has the address <strong>{newEmail}</strong>. You can no longer
            sign in with the old one.
          </Text>

          <Text style={paragraph}>
            <strong>If this wasn&apos;t you</strong>, somebody else can use your account. Tell the
            people who run your Bowrain server at once. For Bowrain Cloud, write to{" "}
            <Link href="mailto:hello@bowrain.cloud" style={link}>
              hello@bowrain.cloud
            </Link>
            .
          </Text>
        </Section>

        <Section style={footer}>
          <Text style={footerText}>© Bowrain. All rights reserved.</Text>
          <Text style={footerText}>
            You received this email because your account had this address until now.
          </Text>
        </Section>
      </Container>
    </Body>
  </Html>
);

export default EmailChangedEmail;

const h1: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "26px",
  fontWeight: "700",
  margin: "0 0 16px",
  lineHeight: "1.2",
};
