import { lazy, useLayoutEffect, useRef } from "react";
import { X } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PaymentForm } from "@neokapi/bowrain-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogPortal,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { PaymentSteps, usePayment, type PaymentCalls, type PaymentFormProps } from "./PaymentSteps";

const StripeCardForm = lazy(() => import("./StripeCardForm"));

export interface CardDialogProps extends Omit<PaymentCalls, "open"> {
  open: () => Promise<PaymentForm>;
  /** When the new card pays for the first time. */
  summary: string;
  publishableKey: string;
  onClose: () => void;
  /** The form in place of Stripe's, for a story or a test. */
  Form?: React.ComponentType<PaymentFormProps>;
}

/**
 * The form for a new card, above the Billing page. The caller moves the focus back when
 * the dialog closes.
 *
 * Stripe adds the confirmation of a bank to the document, outside the dialog. A modal
 * dialog of Radix takes the focus and the clicks away from everything outside it, so this
 * one is not modal: the page behind it is inert instead. A click beside the dialog does
 * not close it, because the details entered so far would be lost.
 */
export function CardDialog({
  summary,
  publishableKey,
  onClose,
  open,
  Form = StripeCardForm,
  ...calls
}: CardDialogProps) {
  const inPage = useRef<HTMLSpanElement>(null);
  const payment = usePayment(true, { ...calls, open: () => open() });

  useLayoutEffect(() => inertPage(inPage.current), []);

  return (
    <>
      <span ref={inPage} hidden />
      <Dialog open modal={false} onOpenChange={(open) => !open && !payment.busy && onClose()}>
        <DialogPortal>
          <div
            className="fixed inset-0 z-50 bg-black/10 supports-backdrop-filter:backdrop-blur-xs"
            data-testid="card-dialog-backdrop"
          />
        </DialogPortal>
        <DialogContent
          showCloseButton={false}
          data-testid="card-dialog"
          // The height of the form changes while the person fills it in, so the top stays in place.
          className="top-4 max-h-[calc(100dvh-2rem)] translate-y-0 grid-rows-[auto_minmax(0,1fr)] sm:top-[8dvh] sm:max-h-[84dvh] sm:max-w-[480px]"
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            (e.currentTarget as HTMLElement).focus();
          }}
          onCloseAutoFocus={(e) => e.preventDefault()}
          onInteractOutside={(e) => e.preventDefault()}
        >
          <div className="flex items-start justify-between gap-4">
            <DialogHeader>
              <DialogTitle>{t("New card")}</DialogTitle>
              <DialogDescription>{summary}</DialogDescription>
            </DialogHeader>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("Close")}
              disabled={payment.busy}
              onClick={onClose}
            >
              <X aria-hidden />
            </Button>
          </div>
          <div className="-mx-4 -mb-4 overflow-y-auto overscroll-contain px-4 pb-4">
            <PaymentSteps
              payment={payment}
              publishableKey={publishableKey}
              unfinished={t("Your new card is not in use yet")}
              Form={Form}
            />
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}

/** Makes the part of the document that contains `el` inert, and returns the function that undoes it. */
function inertPage(el: Element | null): (() => void) | undefined {
  const page = el?.closest<HTMLElement>("body > *");
  if (!page || page.inert) return undefined;
  page.inert = true;
  return () => {
    page.inert = false;
  };
}
