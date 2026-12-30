import { useCallback } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import type { EditorSeats } from "@neokapi/bowrain-client";
import { useApi } from "../../context/ApiContext";
import type { BillingPrice } from "../../types/api";
import { formatMoney } from "./format";

/** The query of the editors, which a change of somebody's role makes out of date. */
export const editorSeatsKey = (workspace: string) => ["editor-seats", workspace];

/** The editors of a workspace, and what a seat for one more costs. */
export interface SeatPrice {
  seats: EditorSeats;
  /** The price of a seat per month. Absent on a server that sells none. */
  price?: BillingPrice;
}

/** Reads the seats and their price. It has no value until then, and none without an answer. */
export function useSeatPrice(workspace: string): SeatPrice | undefined {
  const api = useApi();
  const { data } = useQuery<SeatPrice>({
    queryKey: editorSeatsKey(workspace),
    queryFn: async () => {
      const [seats, plans] = await Promise.all([
        api.billingGetEditors(workspace),
        api.billingGetPlans(workspace).catch(() => undefined),
      ]);
      return { seats, price: plans?.plans.find((p) => p.per_seat)?.price ?? undefined };
    },
    enabled: !!workspace,
  });
  return data;
}

/**
 * Reads the editors again after a change of who may do what. A workspace with too many
 * editors is read-only until they fit its seats, so it reads that again too.
 */
export function useSeatsChanged(workspace: string): () => Promise<unknown> {
  const queryClient = useQueryClient();
  return useCallback(
    () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: editorSeatsKey(workspace) }),
        queryClient.invalidateQueries({ queryKey: ["caller-permissions", workspace] }),
      ]),
    [queryClient, workspace],
  );
}

/** The permissions that make a person an editor. */
const EDITOR_PERMISSIONS: readonly string[] = ["manage_voice", "manage_terms"];

/** Whether a role with these permissions makes a person an editor. */
export function makesEditor(permissions: readonly string[] | undefined): boolean {
  return permissions?.some((p) => EDITOR_PERMISSIONS.includes(p)) ?? false;
}

/**
 * What one more editor costs the workspace, for the choice of a role that makes a
 * person one. Undefined when it costs nothing, as for somebody who is an editor
 * already.
 */
export function seatCost(known: SeatPrice | undefined, userId?: string): string | undefined {
  if (!known || known.seats.editors.some((e) => e.userId === userId)) return undefined;
  const { paidSeats, plannedSeats, trial, editors } = known.seats;
  const price = known.price && formatMoney(known.price.amount, known.price.currency, true);
  if (plannedSeats !== undefined && editors.length >= plannedSeats) {
    return t(
      "{count, plural, one {Not possible while a change to # seat is planned} other {Not possible while a change to # seats is planned}}",
      { count: plannedSeats },
    );
  }
  const seats = plannedSeats ?? paidSeats;
  if (seats !== undefined && seats > editors.length) {
    return t("Takes an editor seat. {free} of {paid} are free", {
      free: seats - editors.length,
      paid: seats,
    });
  }
  if (paidSeats === undefined && !trial) return undefined;
  if (!price) return t("Takes an editor seat");
  return trial
    ? t("Takes an editor seat, {price} a month plus VAT after the trial", { price })
    : t("Takes an editor seat, {price} a month plus VAT", { price });
}

/** Whether one more editor has to wait until the owner undoes a change to fewer seats. */
export function waitsForUndo(known: SeatPrice | undefined): boolean {
  const seats = known?.seats;
  return seats?.plannedSeats !== undefined && seats.editors.length >= seats.plannedSeats;
}

/** Whether the workspace has no seat for one more editor, so the owner acts under Billing first. */
export function needsSeat(known: SeatPrice | undefined, userId?: string): boolean {
  if (!known || known.seats.editors.some((e) => e.userId === userId)) return false;
  const { paidSeats, plannedSeats, editors } = known.seats;
  return editors.length >= (plannedSeats ?? paidSeats ?? Infinity);
}
