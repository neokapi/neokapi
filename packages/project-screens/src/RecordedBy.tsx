// Who recorded a rule or a suggestion: a person, an assistant, or a kapi tool.

import { t } from "@neokapi/i18n-react/runtime";
import { ActorMark } from "@neokapi/ui-primitives";
import type { DigestItem } from "./types";

type Actor = DigestItem["recorded_by"];

/**
 * The mark for who recorded an item: a person by their initials, an assistant
 * by its host's letters and hue, a kapi tool by its own name.
 */
export function RecordedMark({ who, decorative }: { who: Actor; decorative?: boolean }) {
  if (who.kind === "person") {
    return <ActorMark actor="person" name={who.name} size="sm" decorative={decorative} />;
  }
  const actor = who.kind === "tool" ? "kapi" : who.name || "agent";
  return <ActorMark actor={actor} size="sm" decorative={decorative} />;
}

/**
 * The name a kapi tool is shown by: "kapi check" for the check, and "kapi"
 * alone for kapi itself, which files what it sees in the files under the
 * name "kapi".
 */
export function toolName(name?: string): string {
  return name && name !== "kapi" ? `kapi ${name}` : "kapi";
}

/** What a person is called whose account has no name to show. */
export function unnamedMember(): string {
  return t("Unnamed member", "a person whose account has no name");
}

/** What the server calls a person whose account was deleted. */
const FORMER_MEMBER = "Former member";

/** What a person is called whose account was deleted. */
export function formerMember(): string {
  return t("Former member", "a person whose account was deleted");
}

/** A person's name from the server, with a deleted account in the reader's language. */
export function personName(name: string | undefined): string | undefined {
  return name === FORMER_MEMBER ? formerMember() : name;
}

/**
 * The name a person is shown by on a host where many members work: the name
 * the host's member list holds for the id or handle the actor carries. A
 * person with no name is "A member", never the reader. An assistant or a
 * tool is left to RecordedBy.
 */
export function memberName(actor: Actor, nameOf: (id: string) => string): string | undefined {
  if (actor.kind !== "person") return undefined;
  if (!actor.name) return t("A member", "a person the host holds no name for");
  return nameOf(actor.name);
}

/**
 * Who recorded an item: their mark and their name, with the session it came
 * from in the name's tooltip.
 * nameOf gives the name a person is shown by; a person it names nothing for,
 * and with no name of their own, is "you".
 */
export function RecordedBy({
  who,
  nameOf,
}: {
  who: Actor;
  nameOf?: (who: Actor) => string | undefined;
}) {
  const mark = <RecordedMark who={who} decorative />;
  let name: React.ReactNode;
  if (who.kind === "agent") name = who.name || t("an assistant");
  else if (who.kind === "tool") name = toolName(who.name);
  else name = nameOf?.(who) || personName(who.name) || t("you");
  return (
    <span className="inline-flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5">
      {mark}
      <span translate="no" title={who.session ? t("Session {id}", { id: who.session }) : undefined}>
        {name}
      </span>
    </span>
  );
}
