import { Download } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { BillingInvoice } from "@neokapi/bowrain-client";
import {
  Badge,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@neokapi/ui-primitives";
import { formatDay, formatMoney } from "./format";

export interface InvoiceTableProps {
  invoices: BillingInvoice[];
  /** The amounts have VAT in them. */
  addsVat?: boolean;
}

function StatusCell({ status }: { status: BillingInvoice["status"] }) {
  switch (status) {
    case "paid":
      return <Badge variant="secondary">{t("Paid")}</Badge>;
    case "open":
      return <Badge variant="warning">{t("Not paid")}</Badge>;
    case "uncollectible":
      return <Badge variant="outline">{t("Written off")}</Badge>;
  }
}

/** The invoices of a workspace, from the newest, each with its PDF. */
export function InvoiceTable({ invoices, addsVat = false }: InvoiceTableProps) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t("Date")}</TableHead>
          <TableHead className="hidden sm:table-cell">{t("Number")}</TableHead>
          <TableHead className="text-right whitespace-normal">
            {addsVat ? t("Total incl. VAT") : t("Amount")}
          </TableHead>
          <TableHead>{t("Status")}</TableHead>
          <TableHead className="text-right">
            <span className="sr-only">{t("Download")}</span>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {invoices.map((invoice) => (
          <TableRow key={invoice.id}>
            <TableCell className="whitespace-nowrap">{formatDay(invoice.createdAt)}</TableCell>
            <TableCell className="hidden font-mono text-xs text-muted-foreground sm:table-cell">
              {invoice.number}
            </TableCell>
            <TableCell className="text-right tabular-nums">
              {formatMoney(invoice.total, invoice.currency)}
            </TableCell>
            <TableCell>
              <StatusCell status={invoice.status} />
            </TableCell>
            <TableCell className="text-right">
              {invoice.pdfUrl && (
                <a
                  href={invoice.pdfUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 text-sm underline-offset-4 hover:underline"
                  aria-label={t("PDF of invoice {number}", { number: invoice.number })}
                >
                  <Download className="size-3.5" aria-hidden />
                  PDF
                </a>
              )}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
