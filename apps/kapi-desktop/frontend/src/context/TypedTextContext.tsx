// Words a person has typed into a text and not saved. The page that holds them
// says so, and what would take the page away asks first: another page of the
// project, another project, closing its tab.

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";

export interface TypedText {
  /** The tab whose page holds words that are not saved. */
  heldBy: string | null;
  /** Says which tab's page holds words that are not saved, or that none does. */
  hold: (tabID: string | null) => void;
  /**
   * Goes on with `go`, and asks first when words would be lost. `loses` says
   * whether they would be, by the tab that holds them; left out, they would.
   */
  leave: (go: () => void, loses?: (tabID: string) => boolean) => void;
}

const TypedTextContext = createContext<TypedText>({
  heldBy: null,
  hold: () => {},
  leave: (go) => go(),
});

export function TypedTextProvider({ children }: { children: ReactNode }) {
  const [heldBy, setHeldBy] = useState<string | null>(null);
  const held = useRef<string | null>(null);
  const [asking, setAsking] = useState<(() => void) | null>(null);
  const hold = useCallback((tabID: string | null) => {
    held.current = tabID;
    setHeldBy(tabID);
  }, []);
  const leave = useCallback<TypedText["leave"]>((go, loses = () => true) => {
    if (held.current !== null && loses(held.current)) setAsking(() => go);
    else go();
  }, []);
  const value = useMemo(() => ({ heldBy, hold, leave }), [heldBy, hold, leave]);
  return (
    <TypedTextContext.Provider value={value}>
      {children}
      {asking && (
        <LeaveDialog
          onLeave={() => {
            hold(null);
            setAsking(null);
            asking();
          }}
          onStay={() => setAsking(null)}
        />
      )}
    </TypedTextContext.Provider>
  );
}

export const useTypedText = () => useContext(TypedTextContext);

/** Holds the words of a page while there are any, for as long as the page is there. */
export function useHeldText(tabID: string, unsaved: boolean): void {
  const { heldBy, hold } = useTypedText();
  useEffect(() => {
    if (!unsaved) return;
    hold(tabID);
    return () => hold(null);
  }, [hold, tabID, unsaved]);
  // The person chose to leave, and what they chose did not take the page away.
  const released = unsaved && heldBy === null;
  useEffect(() => {
    if (released) hold(tabID);
  }, [released, hold, tabID]);
}

function LeaveDialog({ onLeave, onStay }: { onLeave: () => void; onStay: () => void }) {
  const stay = useRef<HTMLButtonElement>(null);
  return (
    <Dialog open onOpenChange={(open) => !open && onStay()}>
      <DialogContent
        showCloseButton={false}
        data-slot="leave-dialog"
        // Enter keeps the words.
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          stay.current?.focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("Leave without saving?")}</DialogTitle>
          <DialogDescription>{t("The text you wrote is not saved.")}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onLeave}>
            {t("Leave")}
          </Button>
          <Button ref={stay} onClick={onStay}>
            {t("Stay")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
