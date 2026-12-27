import { useId, useState, type FormEvent, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { BillingAddress, BillingDetails, CompanyDetails } from "@neokapi/bowrain-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
} from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { countries } from "./countries";

export interface BillingDetailsDialogProps {
  details?: BillingDetails;
  /** Fails with what is not correct, and the dialog then stays open. */
  onSave: (details: CompanyDetails) => Promise<void>;
  onClose: () => void;
}

const NO_ADDRESS: BillingAddress = {
  line1: "",
  line2: "",
  postalCode: "",
  city: "",
  state: "",
  country: "",
};

/** The form for the company on the invoices. It is open while it is on the page. */
export function BillingDetailsDialog({ details, onSave, onClose }: BillingDetailsDialogProps) {
  const [name, setName] = useState(details?.name ?? "");
  const [address, setAddress] = useState(details?.address ?? NO_ADDRESS);
  const [taxNumber, setTaxNumber] = useState(details?.taxNumber ?? "");
  const [list] = useState(countries);
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState<unknown>(null);
  const id = useId();

  const field = (key: keyof BillingAddress) => ({
    id: `${id}-${key}`,
    value: address[key],
    disabled: saving,
    onChange: (e: { target: { value: string } }) =>
      setAddress((had) => ({ ...had, [key]: e.target.value })),
  });

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setFailed(null);
    const trimmed = Object.fromEntries(
      Object.entries(address).map(([key, value]) => [key, value.trim()]),
    ) as unknown as BillingAddress;
    try {
      await onSave({ name: name.trim(), address: trimmed, taxNumber: taxNumber.trim() });
    } catch (error) {
      setFailed(error);
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && !saving && onClose()}>
      <DialogContent
        className="max-h-[90dvh] overflow-y-auto sm:max-w-[480px]"
        onInteractOutside={(e: Event) => e.preventDefault()}
      >
        <form onSubmit={(e) => void save(e)} className="space-y-4" aria-busy={saving}>
          <DialogHeader>
            <DialogTitle>{t("Billing details")}</DialogTitle>
            <DialogDescription>
              {t("These are on your invoices. The VAT depends on the address.")}
            </DialogDescription>
          </DialogHeader>

          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={t("Company name")} htmlFor={`${id}-name`} wide>
              <Input
                id={`${id}-name`}
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoComplete="organization"
                disabled={saving}
                required
              />
            </Field>
            <Field label={t("Country")} htmlFor={`${id}-country`} wide>
              <select
                {...field("country")}
                autoComplete="country"
                required
                className="h-9 w-full rounded-md border border-input bg-background px-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
              >
                <option value="" disabled>
                  {t("Choose a country")}
                </option>
                {list.map((country) => (
                  <option key={country.code} value={country.code}>
                    {country.name}
                  </option>
                ))}
              </select>
            </Field>
            <Field label={t("Address")} htmlFor={`${id}-line1`} wide>
              <Input {...field("line1")} autoComplete="address-line1" required />
            </Field>
            <Field label={t("Address, second line (optional)")} htmlFor={`${id}-line2`} wide>
              <Input {...field("line2")} autoComplete="address-line2" />
            </Field>
            <Field label={t("Postal code")} htmlFor={`${id}-postalCode`}>
              <Input {...field("postalCode")} autoComplete="postal-code" />
            </Field>
            <Field label={t("City")} htmlFor={`${id}-city`}>
              <Input {...field("city")} autoComplete="address-level2" />
            </Field>
            <Field label={t("State or region (optional)")} htmlFor={`${id}-state`} wide>
              <Input {...field("state")} autoComplete="address-level1" />
            </Field>
            <Field label={t("VAT or tax number (optional)")} htmlFor={`${id}-taxNumber`} wide>
              <Input
                id={`${id}-taxNumber`}
                value={taxNumber}
                onChange={(e) => setTaxNumber(e.target.value)}
                autoComplete="off"
                disabled={saving}
              />
            </Field>
          </div>

          {failed !== null && (
            <ErrorNotice error={failed} title={t("The details were not saved")} variant="inline" />
          )}

          <DialogFooter className="gap-4">
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              {t("Cancel")}
            </Button>
            <Button type="submit" disabled={saving}>
              {saving ? t("Saving…") : t("Save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Field({
  label,
  htmlFor,
  wide = false,
  children,
}: {
  label: string;
  htmlFor: string;
  wide?: boolean;
  children: ReactNode;
}) {
  return (
    <div className={wide ? "sm:col-span-2" : undefined}>
      <Label htmlFor={htmlFor} className="mb-1 text-muted-foreground">
        {label}
      </Label>
      {children}
    </div>
  );
}
