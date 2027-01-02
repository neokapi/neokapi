import { Heading, Hr, Link, Section, Text } from "@react-email/components";
import * as React from "react";
import type { Condition } from "./condition";
import type { PurchaseKind } from "./purchase";
import { SELLER } from "./seller";
import { hr } from "./theme";

/**
 * The Norwegian text of the emails about a purchase. Norwegian law requires it for a
 * customer in Norway. It is a legal text with its own wording, not a translation of the
 * English email, so nothing here goes through the i18n pipeline: each text is inside an
 * element with `translate="no"`.
 */

interface SectionProps {
  /**
   * Keeps the children out of the i18n pipeline, which reads this attribute in the source
   * where the text is. The section sets the same one on its own element.
   */
  translate: "no";
  condition?: Condition;
  children: React.ReactNode;
}

/** The section in Norwegian at the end of an email. */
const NorwegianSection = ({ condition, children }: SectionProps) => (
  <>
    {condition?.start}
    <Section lang="nb" translate="no">
      <Hr style={hr} />
      <Heading as="h2" style={title}>
        På norsk
      </Heading>
      {children}
    </Section>
    {condition?.end}
  </>
);

/** What was bought, in a sentence and in the withdrawal form. */
const bought = (kind: PurchaseKind, plan: string) =>
  kind === "credit_pack" ? "Bowrain, AI-kreditter" : `Bowrain ${plan}, et månedlig abonnement`;

/** The values of the confirmation of a purchase, in their Norwegian form. */
export interface PurchaseInNorwegianProps {
  kind: PurchaseKind;
  workspaceName: string;
  boughtOn: string;
  credits: string;
  amount: string;
  plan: string;
  price: string;
  trialEnds: string;
  withdrawUntil: string;
  condition?: Condition;
}

export const PurchaseInNorwegian = ({
  kind,
  workspaceName,
  boughtOn,
  credits,
  amount,
  plan,
  price,
  trialEnds,
  withdrawUntil,
  condition,
}: PurchaseInNorwegianProps) => (
  <NorwegianSection translate="no" condition={condition}>
    {kind === "trial" && (
      <Text style={text}>
        Du har startet en prøveperiode for Bowrain {plan}, et månedlig abonnement, for
        arbeidsområdet {workspaceName} den {boughtOn}. Du har ikke betalt noe i dag. Første betaling
        er {trialEnds}.
      </Text>
    )}
    {kind === "plan" && (
      <Text style={text}>
        Du har startet abonnementet Bowrain {plan} for arbeidsområdet {workspaceName} den {boughtOn}
        , og har betalt {amount} inkludert mva.
      </Text>
    )}
    {kind === "credit_pack" && (
      <Text style={text}>
        Du har kjøpt {credits} AI-kreditter til arbeidsområdet {workspaceName} den {boughtOn}, og
        har betalt {amount} inkludert mva. Dette er en engangsbetaling. Kredittene utløper ikke.
      </Text>
    )}
    {kind !== "credit_pack" && (
      <Text style={text}>
        {plan} koster {price} per måned for arbeidsområdet, pluss mva. der det gjelder. Abonnementet
        fornyes hver måned til du sier det opp. Du kan si opp når som helst under Billing.
      </Text>
    )}

    <Heading as="h3" style={heading}>
      Angrerett
    </Heading>
    {kind === "trial" ? (
      <Text style={text}>
        Du kan angre til og med {withdrawUntil}, uten å oppgi noen grunn. Når den første betalingen
        er gjort, får du 14 nye dager fra den dagen.
      </Text>
    ) : (
      <Text style={text}>
        Du kan angre til og med {withdrawUntil}, uten å oppgi noen grunn. Du ba oss om å starte med
        en gang. Derfor trekker vi prisen for kredittene du har brukt, fra beløpet du får tilbake.
      </Text>
    )}
    {kind === "credit_pack" ? (
      <Text style={text}>
        Åpne Billing og velg <strong lang="en">Withdraw from purchase</strong>, eller send oss en
        e-post. Du kan bruke dette skjemaet, men du må ikke:
      </Text>
    ) : (
      <Text style={text}>
        Åpne Billing og velg <strong lang="en">Withdraw from contract</strong>, eller send oss en
        e-post. Du kan bruke dette skjemaet, men du må ikke:
      </Text>
    )}
    <Section style={form}>
      <Text style={text}>
        Til {SELLER.company}, {SELLER.addressInNorwegian}, {SELLER.email}:
      </Text>
      <Text style={text}>
        Jeg meddeler herved at jeg ønsker å gå fra min avtale om kjøp av følgende tjeneste:
      </Text>
      <Text style={text}>{bought(kind, plan)}</Text>
      <Text style={text}>Bestilt den: {boughtOn}</Text>
      <Text style={text}>Kundens navn og adresse:</Text>
      <Text style={text}>Arbeidsområdets navn: {workspaceName}</Text>
      <Text style={text}>Dato:</Text>
    </Section>

    <Heading as="h3" style={heading}>
      Selger
    </Heading>
    <Text style={text}>
      {SELLER.company}, organisasjonsnummer {SELLER.organisationNumber}, {SELLER.addressInNorwegian}
      . E-post: <Link href={`mailto:${SELLER.email}`}>{SELLER.email}</Link>.
    </Text>
    <Text style={text}>
      Link, et selskap i Stripe-konsernet, tar imot betalingen for oss og sender kvitteringene.
      Kvitteringen viser beløpet i valutaen du betalte i.
    </Text>
  </NorwegianSection>
);

/** The values of the confirmation of a withdrawal, in their Norwegian form. */
export interface WithdrawalInNorwegianProps {
  kind: PurchaseKind;
  plan: string;
  boughtOn: string;
  amount: string;
  withdrawnAt: string;
  condition?: Condition;
}

export const WithdrawalInNorwegian = ({
  kind,
  plan,
  boughtOn,
  amount,
  withdrawnAt,
  condition,
}: WithdrawalInNorwegianProps) => (
  <NorwegianSection translate="no" condition={condition}>
    {kind === "trial" ? (
      <Text style={text}>
        Vi har mottatt meldingen din om at du angrer på denne avtalen: {bought(kind, plan)}, startet{" "}
        {boughtOn}. Meldingen kom {withdrawnAt}. Abonnementet er avsluttet, og det kommer ingen
        betalinger.
      </Text>
    ) : (
      <Text style={text}>
        Vi har mottatt meldingen din om at du angrer på dette kjøpet: {bought(kind, plan)}, kjøpt{" "}
        {boughtOn}. Meldingen kom {withdrawnAt}.
        {kind === "plan" && " Abonnementet er avsluttet, og det kommer ingen flere betalinger."} Du
        får tilbake {amount}. Pengene går til kortet eller kontoen du betalte med, vanligvis innen 5
        til 10 virkedager.
      </Text>
    )}
  </NorwegianSection>
);

/** The values of the email that a subscription runs, in their Norwegian form. */
export interface SubscriptionRunningInNorwegianProps {
  workspaceName: string;
  plan: string;
  price: string;
  nextPayment: string;
  condition?: Condition;
}

export const SubscriptionRunningInNorwegian = ({
  workspaceName,
  plan,
  price,
  nextPayment,
  condition,
}: SubscriptionRunningInNorwegianProps) => (
  <NorwegianSection translate="no" condition={condition}>
    <Text style={text}>
      Abonnementet Bowrain {plan} for arbeidsområdet {workspaceName} løper fortsatt. Det koster{" "}
      {price} per måned, pluss mva. der det gjelder. Neste betaling er {nextPayment}.
    </Text>
    <Text style={text}>
      Du kan si opp når som helst, uten gebyr: Åpne Billing og velg{" "}
      <strong lang="en">Cancel plan</strong>. Abonnementet avsluttes da ved slutten av måneden du
      har betalt for.
    </Text>
  </NorwegianSection>
);

// ── Local styles ─────────────────────────────────────────────────────────────

const title: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "20px",
  fontWeight: "700",
  margin: "0 0 12px",
};

const heading: React.CSSProperties = {
  color: "#0f172a",
  fontSize: "16px",
  fontWeight: "600",
  margin: "20px 0 8px",
};

const text: React.CSSProperties = {
  color: "#475569",
  fontSize: "14px",
  lineHeight: "1.5",
  margin: "0 0 8px",
};

const form: React.CSSProperties = {
  borderLeft: "3px solid #e2e8f0",
  padding: "4px 0 4px 16px",
};
