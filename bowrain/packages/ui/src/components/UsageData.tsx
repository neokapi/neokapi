import { useId, type ReactNode } from "react";
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Switch,
} from "@neokapi/ui-primitives";
import { X } from "./icons";

/** The page that lists everything Bowrain sends, and what it never sends. */
export const USAGE_DATA_DOCS_URL =
  "https://bowrain.cloud/docs/server/security-and-privacy#analytics";

/** The link to that page. A desktop app opens it in the browser. */
function Details({ openExternal }: { openExternal?: (url: string) => void }) {
  return (
    <a
      href={USAGE_DATA_DOCS_URL}
      target="_blank"
      rel="noopener noreferrer"
      className="underline underline-offset-3 hover:text-foreground"
      onClick={(event) => {
        if (!openExternal) return;
        event.preventDefault();
        openExternal(USAGE_DATA_DOCS_URL);
      }}
    >
      See everything that Bowrain sends
    </a>
  );
}

export interface UsageDataQuestionProps {
  onAnswer: (allowed: boolean) => void;
  /** Hides the question for this sign-in and leaves it without an answer. */
  onClose: () => void;
  openExternal?: (url: string) => void;
  /** Why the answer could not be saved. */
  error?: ReactNode;
}

/**
 * The question whether Bowrain may send usage data, as a strip above the page.
 * It takes no focus and covers nothing, so the person can go on working. Both
 * answers have the same weight and are next to each other in the tab order.
 */
export function UsageDataQuestion({
  onAnswer,
  onClose,
  openExternal,
  error,
}: UsageDataQuestionProps) {
  const title = useId();
  return (
    <section
      aria-labelledby={title}
      data-testid="usage-data-question"
      className="relative flex shrink-0 flex-col gap-3 border-y bg-card px-4 py-3 pr-12 text-sm text-card-foreground md:flex-row md:items-center md:gap-6"
    >
      <div className="min-w-0 flex-1 space-y-1">
        <h2 id={title} className="font-medium">
          Help improve Bowrain?
        </h2>
        <p className="max-w-prose text-muted-foreground">
          Bowrain can send which pages and functions you use, linked to the number of your account,
          without your name or email address. Your texts, file names and project names are never
          sent. This shows us what to improve and what to remove. You can change this in your
          account settings at any time.
        </p>
        <p className="text-muted-foreground">
          <Details openExternal={openExternal} />
        </p>
        {error}
      </div>
      <div className="flex shrink-0 gap-2">
        <Button variant="outline" className="min-w-28" onClick={() => onAnswer(false)}>
          No
        </Button>
        <Button variant="outline" className="min-w-28" onClick={() => onAnswer(true)}>
          Yes, send it
        </Button>
      </div>
      <Button
        variant="ghost"
        size="icon-sm"
        className="absolute top-2 right-2"
        aria-label="Close without an answer"
        onClick={onClose}
      >
        <X />
      </Button>
    </section>
  );
}

export interface UsageDataSettingProps {
  allowed: boolean;
  onChange: (allowed: boolean) => void;
  openExternal?: (url: string) => void;
  /** Why the change could not be saved. */
  error?: ReactNode;
}

/** The same answer in the account settings, where it can change at any time. */
export function UsageDataSetting({
  allowed,
  onChange,
  openExternal,
  error,
}: UsageDataSettingProps) {
  const label = useId();
  return (
    <Card>
      <CardHeader>
        <CardTitle>Usage data</CardTitle>
        <CardDescription>
          Which pages and functions you use, linked to the number of your account, without your name
          or email address. Your texts, file names and project names are never sent. Your choice
          counts in every browser, in the desktop app and on the server.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="flex items-center justify-between gap-4 text-sm">
          <span id={label}>Send usage data</span>
          <Switch aria-labelledby={label} checked={allowed} onCheckedChange={onChange} />
        </div>
        <p className="text-sm text-muted-foreground">
          <Details openExternal={openExternal} />
        </p>
        {error}
      </CardContent>
    </Card>
  );
}
