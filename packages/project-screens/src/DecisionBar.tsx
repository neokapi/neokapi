// The header of an item a person decides: what the item is at the left, and
// the acts open on it at the right, in the same order on every kind of item.
// The act that confirms comes last, at the trailing edge, with the refusal
// before it (page-patterns "Hierarchy"). The bar stays at the top of the pane
// while the item scrolls beneath it.

import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent as FieldKeyEvent,
  type ReactNode,
} from "react";
import {
  Button,
  ChangeButton,
  ListDetailToolbar,
  Popover,
  PopoverTrigger,
  cn,
  useChangesOff,
} from "@neokapi/ui-primitives";
import { AskWhy, type Why } from "./AskWhy";

/** One act of a decision. */
export interface DecisionAction {
  /** Names the act, and the button's `data-slot`. */
  id: string;
  /** What the act is called, in the reader's language. */
  label: ReactNode;
  /** The key that takes it, one character. */
  shortcut?: string;
  /**
   * confirm accepts the item and refuse turns it down. choice is one of several
   * answers that are as good as each other. other decides nothing.
   */
  role: "confirm" | "refuse" | "choice" | "other";
  /** An other act that starts a change. It is off where changes are off, as every decision is. */
  startsChange?: boolean;
  /** What the act does, under its button, where a person has to know it first. */
  effect?: string;
  disabled?: boolean;
  /** Why the act is disabled, or what it does where the label cannot say it. */
  title?: string;
  /** The id of the element that says what the act does. */
  describedBy?: string;
  /** Asks what is wrong before the act is taken. */
  asksWhy?: boolean;
  onAct: (why?: Why) => void;
}

const VARIANT = {
  confirm: "success",
  refuse: "destructive",
  choice: "outline",
  other: "ghost",
} as const;
const ORDER = { other: 0, refuse: 1, choice: 2, confirm: 3 } as const;

/** The elements that keep the keys pressed in them. */
const KEEPS_KEYS =
  'input, textarea, select, [contenteditable="true"], [role="dialog"], [role="menu"], [role="combobox"]';

/** Whether a key press is the page's to answer: no field, dialog or menu has it. */
export function isPageKey(e: KeyboardEvent): boolean {
  if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return false;
  return !(e.target instanceof Element && e.target.closest(KEEPS_KEYS));
}

/**
 * Whether a key press in a field sends what the field holds: Enter, pressed
 * once, and not the Enter that ends the composition of a character.
 */
export function isSubmitKey(e: FieldKeyEvent): boolean {
  return e.key === "Enter" && !e.repeat && !e.nativeEvent.isComposing;
}

/**
 * Gives a page the keys pressed on the window, from the moment it is drawn.
 * The press that drew the page can still be on its way to the window then, and
 * the page does not get it. A page that decides something on a key leaves the
 * repeats of a held one alone: the item after it is drawn at once, and nobody
 * has read it.
 */
export function usePageKeys(onKey: (e: KeyboardEvent) => void, enabled = true, capture = false) {
  // Read through a ref, so the listener is bound once and acts on what is on
  // screen now.
  const latest = useRef(onKey);
  latest.current = onKey;
  useLayoutEffect(() => {
    if (!enabled) return;
    const since = performance.now();
    const listener = (e: KeyboardEvent) => {
      if (e.timeStamp >= since) latest.current(e);
    };
    window.addEventListener("keydown", listener, capture);
    return () => window.removeEventListener("keydown", listener, capture);
  }, [enabled, capture]);
}

/**
 * Takes an act when its key is pressed on the page. A key that is held takes
 * one.
 */
export function useDecisionKeys(actions: readonly DecisionAction[], enabled = true) {
  usePageKeys((e) => {
    if (e.repeat || !isPageKey(e)) return;
    const act = actions.find((a) => a.shortcut === e.key);
    if (!act || act.disabled) return;
    e.preventDefault();
    act.onAct();
  }, enabled);
}

export interface DecisionBarProps {
  /** What the item is, or the question it asks. */
  title: ReactNode;
  /** At most three facts about it, under the title. */
  meta?: ReactNode;
  /** The acts open on it. None draws the title alone. */
  actions?: readonly DecisionAction[];
  /** An act is being recorded: every button waits. */
  busy?: boolean;
  /** Take the acts' keys. A host with a keyboard model of its own leaves them. */
  keyboard?: boolean;
  /** Names the group of buttons. */
  "data-slot"?: string;
  className?: string;
}

export interface DecisionActsProps extends Pick<
  DecisionBarProps,
  "actions" | "busy" | "keyboard" | "data-slot" | "className"
> {
  size?: "sm" | "xs";
}

/** Whether an act changes something: every decision does. */
const changes = (a: Pick<DecisionAction, "role" | "startsChange">): boolean =>
  a.role !== "other" || !!a.startsChange;

/**
 * The acts open on an item, each on its button and its key. The act that
 * confirms comes last.
 */
export function DecisionActs({
  actions: given = [],
  busy = false,
  keyboard = true,
  size = "sm",
  "data-slot": slot = "decision-actions",
  className,
}: DecisionActsProps) {
  const off = useChangesOff() !== undefined;
  const actions = given.map((a) => (off && changes(a) ? { ...a, disabled: true } : a));
  // The act whose question is open.
  const [asking, setAsking] = useState<string>();
  useDecisionKeys(
    actions.map((a) => (a.asksWhy ? { ...a, onAct: () => setAsking(a.id) } : a)),
    keyboard && !busy,
  );
  if (actions.length === 0) return null;
  const shown = [...actions].sort((a, b) => ORDER[a.role] - ORDER[b.role]);
  return (
    <div
      data-slot={slot}
      aria-busy={busy || undefined}
      className={cn("flex flex-wrap items-start gap-1.5", className)}
    >
      {shown.map((a, i) => (
        <DecisionButton
          key={a.id}
          {...a}
          size={size}
          asking={asking === a.id}
          onAsking={(on) => setAsking(on ? a.id : undefined)}
          disabled={busy || a.disabled}
          // Clear space around the refusal, so it is not taken for the other.
          className={cn(i > 0 && a.role !== "other" && "ml-2")}
        />
      ))}
    </div>
  );
}

/** The header of the item being decided, with its acts. */
export function DecisionBar({ title, meta, className, ...acts }: DecisionBarProps) {
  return (
    <ListDetailToolbar
      // The pane's own padding is above the bar, so the bar covers it too.
      className={cn("sticky top-0 z-10 -mx-5 -mt-4 bg-background px-5 pt-4", className)}
      title={
        <span className="flex min-w-0 flex-col gap-0.5">
          <span className="min-w-0">{title}</span>
          {meta && (
            <span
              data-slot="decision-meta"
              className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-[11px] font-normal text-muted-foreground"
            >
              {meta}
            </span>
          )}
        </span>
      }
      actions={acts.actions?.length ? <DecisionActs {...acts} /> : undefined}
    />
  );
}

function DecisionButton({
  id,
  label,
  role,
  startsChange,
  effect,
  shortcut,
  disabled,
  title,
  describedBy,
  asksWhy,
  onAct,
  size,
  asking,
  onAsking,
  className,
}: DecisionAction & {
  size: "sm" | "xs";
  /** The question what is wrong is open. */
  asking: boolean;
  onAsking: (on: boolean) => void;
  className?: string;
}) {
  const says = useId();
  const ActButton = changes({ role, startsChange }) ? ChangeButton : Button;
  const act = (
    <ActButton
      size={size}
      variant={VARIANT[role]}
      data-slot={id}
      aria-keyshortcuts={shortcut}
      disabled={disabled}
      title={title}
      aria-describedby={[describedBy, effect && says].filter(Boolean).join(" ") || undefined}
      onClick={asksWhy ? undefined : () => onAct()}
      // A held Enter presses a button again, which can be the next item's.
      onKeyDown={(e) => e.repeat && e.key === "Enter" && e.preventDefault()}
      className={effect ? undefined : className}
    >
      {label}
      {shortcut && <Shortcut k={shortcut} />}
    </ActButton>
  );
  const button = asksWhy ? (
    <Popover open={asking} onOpenChange={onAsking}>
      <PopoverTrigger asChild>{act}</PopoverTrigger>
      <AskWhy
        label={label}
        onAnswer={(why) => {
          onAsking(false);
          onAct(why);
        }}
      />
    </Popover>
  ) : (
    act
  );
  if (!effect) return button;
  return (
    // The space is behind it, so that one on a line of its own starts at the edge.
    <span className="mr-2 flex max-w-56 flex-col items-start gap-1">
      {button}
      <span id={says} className="text-xs font-normal text-muted-foreground">
        {effect}
      </span>
    </span>
  );
}

/** A key, shown on its button while the button is hovered or focused. */
function Shortcut({ k }: { k: string }) {
  return (
    <kbd
      aria-hidden
      translate="no"
      className="ml-1 hidden rounded border border-current/30 px-1 font-mono text-[10px] leading-4 group-hover/button:inline-block group-focus-visible/button:inline-block"
    >
      {k}
    </kbd>
  );
}
