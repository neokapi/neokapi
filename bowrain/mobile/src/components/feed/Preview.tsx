// The body of a feed card: what the change looked like, the way a post shows
// its media. One preview per kind, drawn from the entry's counts, samples,
// standing and diff. A chip that names a language opens that language's deck.
import {
  CONTEXT_OPERATIONS,
  contextChangeLead,
  contextSamples,
  settingChanges,
  statesWordRule,
  targetChanges,
  type FeedEntry,
  type FeedSample,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { countLabel, languageLabel, stateLabel, parkedOutcome } from "../../lib/feed";
import { standingLabel, termsOpLabel } from "../../lib/labels";
import { Chip, ChipRow, PRISM_FILLS, ProgressRow, SplitBar } from "./parts";

export interface PreviewProps {
  entry: FeedEntry;
  /** Opens the review deck for a language. */
  onOpenLanguage?: (locale: string) => void;
}

function PushPreview({ entry }: PreviewProps) {
  const muted = useCSSVariable("--color-muted-foreground");
  const c = entry.counts;
  return (
    <ChipRow>
      {entry.stream ? (
        <Chip leading={<Ionicons name="git-branch-outline" size={13} color={String(muted)} />}>
          {entry.stream}
        </Chip>
      ) : null}
      {c.collections && !c.pushes ? (
        <Chip>
          {t(
            "{count, plural, one {{count, number} collection} other {{count, number} collections}}",
            { count: c.collections },
          )}
        </Chip>
      ) : null}
      {c.files !== undefined && !c.pushes ? (
        <Chip>
          {t("{count, plural, one {{count, number} file} other {{count, number} files}}", {
            count: c.files,
          })}
        </Chip>
      ) : null}
      {c.blocks !== undefined ? (
        <Chip tone="accent">
          {t("{count, plural, one {{count, number} block} other {{count, number} blocks}}", {
            count: c.blocks,
          })}
        </Chip>
      ) : null}
      {c.files_removed ? (
        <Chip tone="removed">
          {t(
            "{count, plural, one {{count, number} file removed} other {{count, number} files removed}}",
            { count: c.files_removed },
          )}
        </Chip>
      ) : null}
      {c.source_proposed ? (
        <Chip>
          {t(
            "{count, plural, one {{count, number} source approval sent for review} other {{count, number} source approvals sent for review}}",
            { count: c.source_proposed },
          )}
        </Chip>
      ) : null}
    </ChipRow>
  );
}

function RunPreview({ entry, onOpenLanguage }: PreviewProps) {
  const standing = entry.standing ?? [];
  if (standing.length === 0) {
    return (
      <ChipRow>
        {(entry.locales ?? []).map((l) => (
          <Chip key={l} onPress={onOpenLanguage ? () => onOpenLanguage(l) : undefined}>
            {languageLabel(l, activeLocale())}
          </Chip>
        ))}
      </ChipRow>
    );
  }
  return (
    <View className="gap-3">
      {standing.map((s, i) => {
        const units = Math.max(s.units ?? 0, s.produced ?? 0);
        const fraction = units > 0 ? (s.produced ?? 0) / units : s.state === "shippable" ? 1 : 0;
        // A parked language waits on what its run waits on: review, a
        // person, or a problem the card's sentence names.
        const state = standingLabel(s.state === "parked" ? parkedOutcome(entry) : s.state);
        return (
          <ProgressRow
            key={s.locale}
            label={languageLabel(s.locale, activeLocale())}
            fraction={fraction}
            value={`${t("{count, plural, one {{count, number} translation} other {{count, number} translations}}", { count: s.produced ?? 0 })} · ${state}`}
            fill={PRISM_FILLS[i % PRISM_FILLS.length]}
            onPress={onOpenLanguage ? () => onOpenLanguage(s.locale) : undefined}
          />
        );
      })}
    </View>
  );
}

function ReviewPreview({ entry, onOpenLanguage }: PreviewProps) {
  const c = entry.counts;
  const locale = entry.locales?.[0];
  return (
    <View className="gap-3">
      {locale ? (
        <ChipRow>
          <Chip
            tone="accent"
            testID={`feed-language-${locale}`}
            onPress={onOpenLanguage ? () => onOpenLanguage(locale) : undefined}
          >
            {languageLabel(locale, activeLocale())}
          </Chip>
        </ChipRow>
      ) : null}
      <SplitBar
        segments={[
          {
            key: "approved",
            value: (c.approved ?? 0) + (c.bulk_approved ?? 0),
            colour: "bg-primary",
            label: t("Approved"),
          },
          { key: "edited", value: c.edited ?? 0, colour: "bg-prism-3", label: t("Changed") },
          {
            key: "rejected",
            value: c.rejected ?? 0,
            colour: "bg-corrective",
            label: t("Rejected"),
          },
          {
            key: "unreviewed",
            value: c.unreviewed ?? 0,
            colour: "bg-prism-2",
            label: t("Sent back"),
          },
          {
            key: "source_accepted",
            value: c.source_accepted ?? 0,
            colour: "bg-prism-4",
            label: t("Source accepted"),
          },
          {
            key: "source_declined",
            value: c.source_declined ?? 0,
            colour: "bg-prism-5",
            label: t("Source declined"),
          },
        ]}
      />
    </View>
  );
}

function axesText(c: Record<string, string> | undefined): string {
  return Object.values(c ?? {}).join(" · ");
}

/** Collection chips a recipe card shows before it counts the rest. */
const COLLECTION_CHIPS = 3;

function RecipePreview({ entry, onOpenLanguage }: PreviewProps) {
  const { added, removed } = targetChanges(entry);
  const collections = entry.diff?.collections ?? [];
  return (
    <ChipRow>
      {added.map((l) => (
        <Chip
          key={`+${l}`}
          tone="added"
          onPress={onOpenLanguage ? () => onOpenLanguage(l) : undefined}
        >
          {`+ ${languageLabel(l, activeLocale())}`}
        </Chip>
      ))}
      {removed.map((l) => (
        <Chip key={`-${l}`} tone="removed">
          {`− ${languageLabel(l, activeLocale())}`}
        </Chip>
      ))}
      {collections.slice(0, COLLECTION_CHIPS).map((col) => (
        <Chip
          key={`c-${col.name}`}
          tone={col.change === "added" ? "added" : col.change === "removed" ? "removed" : "accent"}
        >
          {col.change === "added"
            ? `+ ${col.name}`
            : col.change === "removed"
              ? `− ${col.name}`
              : `${col.name}: ${axesText(col.before)} → ${axesText(col.after)}`}
        </Chip>
      ))}
      {collections.length > COLLECTION_CHIPS ? (
        <Chip>{t("+{count, number} more", { count: collections.length - COLLECTION_CHIPS })}</Chip>
      ) : null}
      {settingChanges(entry).map((s) => (
        <Chip key={`s-${s.name}`}>{`${s.name}: ${s.after || "–"}`}</Chip>
      ))}
    </ChipRow>
  );
}

/** What of the change waits for a person, beside what is in force. */
function WaitingChip({ entry }: PreviewProps) {
  const n = contextChangeLead(entry)?.waiting ?? 0;
  return n > 0 ? <Chip>{countLabel({ key: "propose", n }, activeLocale())}</Chip> : null;
}

/** One term, word rule or voice that a context change is about. */
function SampleChip({ sample: s }: { sample: FeedSample }) {
  return (
    <View className="bg-chip max-w-full rounded-xl px-3 py-2">
      <Text className="text-chip-foreground text-[14px]">
        {s.replacement ? <Text className="font-semibold">{s.replacement}</Text> : null}
        {s.replacement && s.term ? "  ←  " : null}
        {s.term ? (
          <Text className={statesWordRule(s) ? "line-through opacity-80" : "font-semibold"}>
            {s.term}
          </Text>
        ) : null}
      </Text>
    </View>
  );
}

function ContextPreview({ entry }: PreviewProps) {
  const { samples, more } = contextSamples(entry);
  if (samples.length === 0) {
    return null;
  }
  const notes = samples.filter((s) => s.kind === "note");
  const words = samples.filter((s) => s.kind !== "note");
  return (
    <View className="gap-2">
      {words.length > 0 ? (
        <ChipRow testID="context-samples">
          {words.map((s, i) => (
            <SampleChip key={i} sample={s} />
          ))}
        </ChipRow>
      ) : null}
      {notes.map((s, i) => (
        <View key={i} className="border-prism-4 border-l-2 pl-3">
          <Text className="text-foreground text-[14px] italic" numberOfLines={3}>
            {s.text}
          </Text>
        </View>
      ))}
      {more > 0 ? (
        <Text className="text-muted-foreground text-[13px]">
          {t("+{count, number} more", { count: more })}
        </Text>
      ) : null}
      {contextChangeLead(entry)?.waiting ? (
        <ChipRow>
          <WaitingChip entry={entry} />
        </ChipRow>
      ) : null}
    </View>
  );
}

const STATE_TONE: Record<string, string> = {
  merged: "bg-added",
  approved: "bg-added",
  rejected: "bg-removed",
  abandoned: "bg-muted",
  superseded: "bg-muted",
};

function ChangeSetPreview({ entry }: PreviewProps) {
  const ops = Object.entries(entry.counts).filter(([, n]) => n > 0);
  return (
    <View className="gap-2">
      <View className="flex-row items-center gap-2">
        {entry.state ? (
          <View className={`${STATE_TONE[entry.state] ?? "bg-chip"} rounded-md px-2 py-0.5`}>
            <Text className="text-foreground text-[12px] font-semibold uppercase">
              {stateLabel(entry.state)}
            </Text>
          </View>
        ) : null}
        {entry.name ? (
          <Text className="text-foreground flex-1 text-[14px]" numberOfLines={1}>
            {entry.name}
          </Text>
        ) : null}
      </View>
      {ops.length > 0 ? (
        <ChipRow>
          {ops.map(([op, n]) => (
            <Chip key={op}>{termsOpLabel(op.replace(/\./g, "_"), n) ?? `${n} ${op}`}</Chip>
          ))}
        </ChipRow>
      ) : null}
    </View>
  );
}

function ContextFallback({ entry }: PreviewProps) {
  const kinds = Object.entries(entry.counts).filter(
    ([k, n]) => !CONTEXT_OPERATIONS.includes(k) && n > 0,
  );
  return (
    <ChipRow>
      {kinds.map(([k, n]) => (
        <Chip key={k} tone="accent">
          {countLabel({ key: k, n }, activeLocale())}
        </Chip>
      ))}
      <WaitingChip entry={entry} />
    </ChipRow>
  );
}

/** The preview of one entry, or null for a kind with nothing to show. */
export function Preview(props: PreviewProps) {
  switch (props.entry.kind) {
    case "push":
      return <PushPreview {...props} />;
    case "convergence_activity":
      return <RunPreview {...props} />;
    case "review_summary":
      return <ReviewPreview {...props} />;
    case "recipe_change":
      return <RecipePreview {...props} />;
    case "context_change":
      return (props.entry.samples?.length ?? 0) > 0 ? (
        <ContextPreview {...props} />
      ) : (
        <ContextFallback {...props} />
      );
    case "change_set":
      return <ChangeSetPreview {...props} />;
    default:
      return null;
  }
}
