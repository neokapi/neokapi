import type { PassageMark } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import * as React from "react";
import { findingToneBadgeClass } from "../../lib/finding-severity";
import { DirectionalText } from "../../lib/text-direction";
import { cn } from "../../lib/utils";
import { ActorMark, actorLabel } from "../ui/actor-mark";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { CONTENT_STATUS_LADDER, StatusBadge } from "../ui/status-badge";
import { When } from "../ui/when";
import {
  MARK_KINDS,
  markKindName,
  markOutcome,
  markReasons,
  markTone,
  wordingToShow,
  type MarkTone,
} from "./words";
import styles from "./PassageView.module.css";

/** What a mark's details need from the host. */
export interface MarkHost {
  /** Opens the thing a mark stands for. Absent, the details have no button. */
  onOpenMark?: (mark: PassageMark) => void;
  /** The display name of whoever made a mark. */
  nameOf?: (by: string) => string | undefined;
  /** The language a proposed wording is written in, for its direction. */
  localeOf?: (mark: PassageMark) => string | undefined;
}

export const MarkHostContext = React.createContext<MarkHost>({});

/** The icon of a kind, in the tone of the mark it stands for. */
export function MarkIcon({
  mark,
  className,
}: {
  mark: PassageMark;
  className?: string;
}): React.ReactElement {
  const Icon = MARK_KINDS[mark.kind].icon;
  return (
    <span className={cn(styles.tone, className)} data-tone={markTone(mark)} data-kind={mark.kind}>
      <Icon aria-hidden className="size-full" />
    </span>
  );
}

/** The name of whoever made a mark, or nothing where nobody is recorded. */
export function useMaker(): (mark: PassageMark) => string | undefined {
  const { nameOf } = React.useContext(MarkHostContext);
  return (mark) => (mark.by ? (nameOf?.(mark.by) ?? actorLabel(mark.by)) : undefined);
}

const isStatus = (state: string | undefined): state is string =>
  !!state && (CONTENT_STATUS_LADDER as readonly string[]).includes(state);

const badgeTone = (tone: MarkTone) => findingToneBadgeClass(tone === "plain" ? "muted" : tone);

/** Everything a mark carries, for a reader who opened it. */
function MarkDetails({ mark }: { mark: PassageMark }): React.ReactElement {
  const host = React.useContext(MarkHostContext);
  const outcome = markOutcome(mark);
  const wording = wordingToShow(mark);
  const name = useMaker()(mark);
  return (
    <li className="flex gap-2.5" data-mark-details={mark.kind}>
      <MarkIcon mark={mark} className="mt-0.5 size-4 shrink-0" />
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-[11px] text-muted-foreground">{markKindName(mark.kind)}</span>
          {outcome && (
            <Badge variant="outline" className={cn("h-4 text-[10px]", badgeTone(markTone(mark)))}>
              {outcome}
            </Badge>
          )}
          {!outcome && isStatus(mark.state) && (
            <StatusBadge ladder="content" status={mark.state} compact />
          )}
        </div>
        <p className="text-sm break-words text-foreground" translate="no">
          {mark.title}
        </p>
        {markReasons(mark) && <p className="text-sm text-muted-foreground">{markReasons(mark)}</p>}
        {wording && (
          <p className="text-sm break-words">
            <span className="block text-[11px] text-muted-foreground">
              {mark.kind === "proposal" ? t("Proposed wording") : t("Use instead")}
            </span>
            <DirectionalText locale={host.localeOf?.(mark)} translate="no">
              {wording}
            </DirectionalText>
          </p>
        )}
        {(name || mark.at) && (
          <p className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
            {name && mark.by && (
              <>
                <ActorMark actor={mark.by} name={name} size="sm" decorative />
                <span translate="no">{name}</span>
              </>
            )}
            {mark.at && <When iso={mark.at} dateStyle="medium" timeStyle="none" />}
          </p>
        )}
        {host.onOpenMark && (
          <Button
            variant="outline"
            size="xs"
            className="mt-1 self-start"
            onClick={() => host.onOpenMark?.(mark)}
          >
            {MARK_KINDS[mark.kind].open}
          </Button>
        )}
      </div>
    </li>
  );
}

/** What a mark says to somebody who hears the text rather than sees it. */
export function markSummary(marks: readonly PassageMark[]): string {
  return marks
    .map((m) => [`${markKindName(m.kind)}: ${m.title}`, markReasons(m)].filter(Boolean).join(". "))
    .join(". ");
}

/**
 * A place in the text that opens what is recorded there.
 *
 * It opens on a click, on a tap and when it takes the keyboard's focus. Focus
 * alone leaves the reader in the text, so Tab goes on to the next mark and the
 * details follow. Enter moves into them, and Escape comes back.
 */
export function MarkTrigger({
  marks,
  tabStop = true,
  className,
  children,
  ...rest
}: {
  marks: readonly PassageMark[];
  /** Whether Tab stops here. The later pieces of one mark are passed over. */
  tabStop?: boolean;
  className?: string;
  children: React.ReactNode;
} & { [attr: `data-${string}`]: string | undefined }): React.ReactElement {
  const [open, setOpen] = React.useState(false);
  const details = React.useRef<HTMLDivElement>(null);
  // A press focuses the mark before it clicks it. Opening on that focus would
  // make the click close what it was meant to open.
  const pressed = React.useRef(false);
  // Coming back from the details is a focus too, and it must not open them.
  const returning = React.useRef(false);

  const enter = () => {
    setOpen(true);
    // The details are drawn after this, so the focus moves once they are.
    requestAnimationFrame(() => details.current?.focus());
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        asChild
        type={undefined}
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          pressed.current = false;
          // A drag that ends here was selecting text.
          if (window.getSelection()?.isCollapsed === false) return;
          setOpen((was) => !was);
        }}
        onKeyDown={(e) => {
          if (e.key !== "Enter" && e.key !== " ") return;
          e.preventDefault();
          e.stopPropagation();
          enter();
        }}
        onPointerDown={() => {
          pressed.current = true;
        }}
        onFocus={() => {
          if (!pressed.current && !returning.current) setOpen(true);
        }}
        onBlur={() => {
          pressed.current = false;
        }}
      >
        <span
          role="button"
          tabIndex={tabStop ? 0 : -1}
          aria-description={markSummary(marks)}
          className={cn(styles.trigger, className)}
          {...rest}
        >
          {children}
        </span>
      </PopoverTrigger>
      <PopoverContent
        ref={details}
        align="start"
        collisionPadding={12}
        className="w-80 max-w-[calc(100vw-1.5rem)] p-3"
        aria-label={t("Recorded about this text")}
        // Drawn outside the view, which marks its own words the same way.
        data-sensitive=""
        onOpenAutoFocus={(e) => e.preventDefault()}
        onCloseAutoFocus={(e) => {
          // Whatever took the focus keeps it. With nothing focused, the
          // details had it, and it goes back to the mark.
          if (document.activeElement && document.activeElement !== document.body) {
            e.preventDefault();
            return;
          }
          returning.current = true;
          requestAnimationFrame(() => {
            returning.current = false;
          });
        }}
      >
        <ul className="flex max-h-80 flex-col gap-3 overflow-y-auto">
          {marks.map((m, i) => (
            <MarkDetails key={`${m.kind}:${m.id}:${i}`} mark={m} />
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
