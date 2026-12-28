import { t } from "@neokapi/i18n-react/runtime";
import { Button, SelectItem } from "@neokapi/ui-primitives";
import { needsSeat, seatCost, waitsForUndo, type SeatPrice } from "./seatPrice";

/** A role in a list of roles, with what it costs. */
export function RoleItem({ value, label, cost }: { value: string; label: string; cost?: string }) {
  return (
    <SelectItem value={value} textValue={label}>
      <span className="flex flex-col items-start">
        <span>{label}</span>
        {cost && <span className="text-[11px] text-muted-foreground">{cost}</span>}
      </span>
    </SelectItem>
  );
}

export interface SeatNoteProps {
  known?: SeatPrice;
  /** The person who gets the role, when they are known. */
  userId?: string;
  /** Opens the Billing page. Absent for a person who cannot buy a seat. */
  onOpenBilling?: () => void;
}

/** What the selected role costs, below its field. Nothing for a role that is free. */
export function SeatNote({ known, userId, onOpenBilling }: SeatNoteProps) {
  const cost = seatCost(known, userId);
  if (!cost) return null;
  const missing = needsSeat(known, userId);
  return (
    <div className="mt-1.5 text-xs text-muted-foreground" data-testid="seat-note">
      <p>{cost}</p>
      {missing && onOpenBilling && (
        <Button variant="link" size="sm" className="h-auto p-0 text-xs" onClick={onOpenBilling}>
          {t("Open Billing")}
        </Button>
      )}
      {missing && !onOpenBilling && (
        <p>
          {waitsForUndo(known)
            ? t("The workspace owner can undo that change under Billing.")
            : t("The workspace owner adds it under Billing.")}
        </p>
      )}
    </div>
  );
}
