// A host turns changes off for the whole app in one place, for example while a
// workspace is read-only. Every button and menu item that starts a change is
// then off, with the reason as its title. What still works stays a Button or a
// DropdownMenuItem.

import * as React from "react";

import { Button } from "./button";
import { DropdownMenuItem } from "./dropdown-menu";
import { cn } from "../../lib/utils";

const ChangesOffContext = React.createContext<string | undefined>(undefined);

/** Turns off what starts a change inside it, while there is a `reason`. */
export function ChangesOff({
  reason,
  children,
}: {
  /** Why nothing can be changed, in the reader's language. */
  reason?: string;
  children?: React.ReactNode;
}) {
  return <ChangesOffContext value={reason}>{children}</ChangesOffContext>;
}

/** Why nothing can be changed here. Undefined where changes are on. */
export function useChangesOff(): string | undefined {
  return React.useContext(ChangesOffContext);
}

/** A Button that starts a change. */
export function ChangeButton({
  asChild,
  className,
  children,
  ...props
}: React.ComponentProps<typeof Button>) {
  const off = useChangesOff();
  if (off === undefined) {
    return (
      <Button asChild={asChild} className={className} {...props}>
        {children}
      </Button>
    );
  }
  return (
    <Button
      {...props}
      disabled
      title={off}
      // A disabled Button gets no pointer events, and then its title does not show.
      className={cn(className, "disabled:pointer-events-auto disabled:cursor-not-allowed")}
    >
      {/* A link cannot be disabled, so its text moves to the button. */}
      {asChild && React.isValidElement<React.PropsWithChildren>(children)
        ? children.props.children
        : children}
    </Button>
  );
}

/** A DropdownMenuItem that starts a change. */
export function ChangeMenuItem({
  className,
  ...props
}: React.ComponentProps<typeof DropdownMenuItem>) {
  const off = useChangesOff();
  if (off === undefined) return <DropdownMenuItem className={className} {...props} />;
  return (
    <DropdownMenuItem
      {...props}
      disabled
      title={off}
      // A disabled item still gets the click when it gets pointer events.
      onClick={undefined}
      onSelect={undefined}
      className={cn(
        className,
        "data-disabled:pointer-events-auto data-disabled:cursor-not-allowed",
      )}
    />
  );
}
