import { cn } from "../../lib/utils";

/**
 * A grey shape in the place of content. Its colour is a tint of the text colour:
 * `bg-muted` is the colour of a card in one of the dark palettes, and a shape in
 * that colour cannot be seen on a card.
 */
function Skeleton({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="skeleton"
      className={cn(
        "rounded-md bg-foreground/[0.07] relative overflow-hidden",
        "after:absolute after:inset-0 after:translate-x-[-100%]",
        "after:bg-gradient-to-r after:from-transparent after:via-foreground/[0.06] after:to-transparent",
        "motion-safe:after:animate-shimmer",
        className,
      )}
      {...props}
    />
  );
}

export { Skeleton };
