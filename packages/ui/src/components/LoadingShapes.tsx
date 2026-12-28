import * as React from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "../lib/utils";
import { ListDetail, ListDetailPane } from "./ui/list-detail";
import { Skeleton } from "./ui/skeleton";

/**
 * What a first load shows: grey shapes in the place of the content, until the
 * content is there. Each shape has the row heights, the padding and the corners
 * of the content it stands for, so the page does not move when it arrives. The
 * rule is in `packages/ui/docs/page-patterns.md`, section Loading.
 *
 * Every shape is a `LoadingFrame`, and frames can be nested: a page's skeleton
 * is a frame around the shape the page itself draws once its code is there.
 *
 *     // The route, while the page's code loads
 *     <LoadingFrame>
 *       <PageHeaderShape />
 *       <TermsShape />
 *     </LoadingFrame>
 *     // The page, while its terms load
 *     <PageHeader title="Terms" />
 *     <TermsShape />
 */

const InFrame = React.createContext(false);

/**
 * One part of the screen that loads. A screen reader reads "Loading" once for
 * it, and passes over the shapes inside, which have no text.
 */
export function LoadingFrame({ children, ...props }: React.ComponentProps<"div">) {
  const nested = React.useContext(InFrame);
  const ref = React.useRef<HTMLDivElement>(null);
  // One start for the movement of every shape on view, so they move together
  // and go on without a jump where one frame takes the place of another.
  React.useLayoutEffect(() => {
    if (nested) return;
    for (const a of ref.current?.getAnimations?.({ subtree: true }) ?? []) a.startTime = 0;
  }, [nested]);
  if (nested) return <div {...props}>{children}</div>;
  return (
    <div ref={ref} role="status" data-slot="loading" {...props}>
      <span className="sr-only">{t("Loading", "read by a screen reader")}</span>
      <InFrame value={true}>{children}</InFrame>
    </div>
  );
}

const times = <T,>(count: number, draw: (i: number) => T): T[] =>
  Array.from({ length: count }, (_, i) => draw(i));

/** The widths of lines of text, in turn, so that rows do not look like a block. */
const WIDTHS = ["w-3/5", "w-2/5", "w-1/2", "w-2/3", "w-1/3", "w-11/20"];

const TEXT = {
  xs: ["h-4", "h-2.5"],
  sm: ["h-5", "h-3"],
  base: ["h-6", "h-3.5"],
  xl: ["h-7", "h-5"],
} as const;

/** A line of text: a bar in the middle of the line height of its size. */
export function TextShape({
  size = "sm",
  className = "w-1/2",
}: {
  size?: keyof typeof TEXT;
  /** The width of the text. */
  className?: string;
}) {
  const [line, bar] = TEXT[size];
  return (
    <div className={cn("flex max-w-full items-center", line)}>
      <Skeleton className={cn(bar, className)} />
    </div>
  );
}

/** The line under the title of a page, such as a count. It is the `subtitle` of a `PageHeader`. */
export function SubtitleShape() {
  return <TextShape size="xs" className="w-16" />;
}

/** A few lines of text, the last one short. */
export function LinesShape({ lines = 3, className }: { lines?: number; className?: string }) {
  return (
    <LoadingFrame className={className}>
      {times(lines, (i) => (
        <TextShape
          key={i}
          className={i === lines - 1 ? "w-2/5" : ["w-full", "w-11/12", "w-4/5"][i % 3]}
        />
      ))}
    </LoadingFrame>
  );
}

/** The title row of a page, with its actions. It takes the place of a `PageHeader`. */
export function PageHeaderShape({
  subtitle = false,
  actions = 0,
  className,
}: {
  subtitle?: boolean;
  /** How many buttons the page has beside its title. */
  actions?: number;
  className?: string;
}) {
  return (
    <LoadingFrame
      className={cn("mb-6 flex flex-wrap items-center justify-between gap-x-4 gap-y-3", className)}
    >
      <div>
        <TextShape size="xl" className="w-40" />
        {subtitle && (
          <div className="mt-0.5">
            <TextShape size="xs" className="w-24" />
          </div>
        )}
      </div>
      {actions > 0 && (
        <div className="flex flex-wrap gap-2">
          {times(actions, (i) => (
            <Skeleton key={i} className="h-8 w-28" />
          ))}
        </div>
      )}
    </LoadingFrame>
  );
}

const ROWS = {
  /** Rows on the page, with a line between them. */
  plain: ["divide-y divide-border", "py-2"],
  /** Rows in one card, with a line between them. */
  card: ["divide-y divide-border/60 overflow-hidden rounded-xl border bg-card", "px-4 py-3"],
  /** One `ItemCard` for each row. */
  cards: ["space-y-2", "rounded-xl border bg-card p-4"],
  /** The one-line rows of a `ListDetailList`. */
  list: ["space-y-px p-2", "min-h-9 px-2 py-1.5"],
} as const;

/** A list of rows. */
export function RowsShape({
  rows = 6,
  look = "plain",
  mark = false,
  second = false,
  trail = false,
  className,
  rowClassName,
}: {
  rows?: number;
  look?: keyof typeof ROWS;
  /** Whether a row starts with an icon or a picture: its size. */
  mark?: false | "icon" | "avatar";
  /** Whether a row has a second, smaller line. */
  second?: boolean;
  /** Whether something stands at the end of a row, such as a count. */
  trail?: boolean;
  className?: string;
  rowClassName?: string;
}) {
  const [list, row] = ROWS[look];
  return (
    <LoadingFrame className={className}>
      <div className={list}>
        {times(rows, (i) => (
          <div key={i} className={cn("flex items-center gap-3", row, rowClassName)}>
            {mark && (
              <Skeleton
                className={cn(
                  "shrink-0",
                  mark === "avatar" ? "size-8 rounded-full" : "mx-0.5 size-4 rounded",
                )}
              />
            )}
            <div className="min-w-0 flex-1">
              <TextShape className={WIDTHS[i % WIDTHS.length]} />
              {second && <TextShape size="xs" className={WIDTHS[(i + 2) % WIDTHS.length]} />}
            </div>
            {trail && <Skeleton className="h-3 w-10 shrink-0" />}
          </div>
        ))}
      </div>
    </LoadingFrame>
  );
}

/** A table: its column titles, then rows. The first column takes the free width. */
export function TableShape({
  columns = 4,
  rows = 6,
  second = false,
  padded = false,
  className,
}: {
  columns?: number;
  rows?: number;
  /** Whether the first column has a second, smaller line. */
  second?: boolean;
  /** Whether the table is in a card, with space around its cells. */
  padded?: boolean;
  className?: string;
}) {
  const cells = (first: React.ReactNode, bar: string) => (
    <>
      <div className={cn("min-w-0 flex-1", padded ? "px-4" : "pr-2")}>{first}</div>
      {times(columns - 1, (i) => (
        <div key={i} className={cn("w-28 shrink-0 max-md:hidden", padded ? "px-4" : "px-2")}>
          <Skeleton className={bar} />
        </div>
      ))}
    </>
  );
  return (
    <LoadingFrame className={className}>
      <div className="flex h-10 items-center border-b">
        {cells(<Skeleton className="h-2.5 w-16" />, "h-2.5 w-14")}
      </div>
      {times(rows, (i) => (
        <div
          key={i}
          className={cn("flex items-center border-b last:border-0", padded ? "py-2.5" : "py-2")}
        >
          {cells(
            <>
              <TextShape className={WIDTHS[i % WIDTHS.length]} />
              {second && <TextShape size="xs" className={WIDTHS[(i + 2) % WIDTHS.length]} />}
            </>,
            "h-3 w-20",
          )}
        </div>
      ))}
    </LoadingFrame>
  );
}

/** The selected item of a list: its name and actions, then what it holds. */
export function DetailShape({
  actions = 2,
  children,
  className,
}: {
  actions?: number;
  /** What the pane shows under its toolbar. Lines of text without it. */
  children?: React.ReactNode;
  className?: string;
}) {
  return (
    <LoadingFrame className={className}>
      <ListDetailPane>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-2.5">
          <TextShape className="w-48" />
          <div className="flex gap-1.5">
            {times(actions, (i) => (
              <Skeleton key={i} className="h-8 w-20" />
            ))}
          </div>
        </div>
        {children ?? (
          <>
            <LinesShape />
            <LinesShape lines={2} />
          </>
        )}
      </ListDetailPane>
    </LoadingFrame>
  );
}

/** A list with a detail pane: what stands above the rows, the rows, and the pane. */
export function ListDetailShape({
  listWidth,
  above,
  rows = <RowsShape look="list" mark="icon" trail rows={9} />,
  detail = <DetailShape />,
  className,
}: {
  listWidth?: number;
  /** What the list has above its rows, such as `SearchShape`. */
  above?: React.ReactNode;
  rows?: React.ReactNode;
  detail?: React.ReactNode;
  className?: string;
}) {
  return (
    <LoadingFrame className={cn("h-full min-h-0", className)}>
      <ListDetail
        listWidth={listWidth}
        list={
          <>
            {above}
            {rows}
          </>
        }
        detail={detail}
      />
    </LoadingFrame>
  );
}

/** The search box of a list pane, and the row of filters under it. */
export function SearchShape({ filters = true }: { filters?: boolean }) {
  return (
    <LoadingFrame className="space-y-1.5 px-2 pt-2 pb-1">
      <Skeleton className="h-8 w-full" />
      {filters && <Skeleton className="h-8 w-full" />}
    </LoadingFrame>
  );
}

/** A document: a heading, then paragraphs. */
export function DocumentShape({
  paragraphs = 4,
  className,
}: {
  paragraphs?: number;
  className?: string;
}) {
  return (
    <LoadingFrame className={cn("space-y-6", className)}>
      <Skeleton className="h-6 w-1/2" />
      {times(paragraphs, (i) => (
        <LinesShape key={i} lines={i % 2 === 0 ? 3 : 2} />
      ))}
    </LoadingFrame>
  );
}

/** Settings: a label at the left and its control at the right, as `SettingsRow` has them. */
export function FieldsShape({ rows = 4, className }: { rows?: number; className?: string }) {
  return (
    <LoadingFrame className={className}>
      {times(rows, (i) => (
        <div
          key={i}
          className="grid gap-2 py-3 md:grid-cols-[minmax(10rem,16rem)_minmax(0,1fr)] md:gap-8"
        >
          <div className="md:pt-2">
            <TextShape className="w-28" />
          </div>
          <Skeleton className="h-9 w-full max-w-sm" />
        </div>
      ))}
    </LoadingFrame>
  );
}
