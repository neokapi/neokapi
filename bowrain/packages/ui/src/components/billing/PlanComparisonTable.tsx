import type { BillingPlan } from "../../types/api";
import { cn } from "@neokapi/ui-primitives";
import { Check, X } from "lucide-react";

/** A plan as a column of the table. */
export interface ComparedPlan {
  id: BillingPlan;
  name: string;
}

export interface ComparisonFeature {
  label: string;
  /** What each plan has of it, by the id of the plan. */
  values: Record<BillingPlan, string | boolean>;
}

export interface PlanComparisonTableProps {
  /** The columns, in their order. */
  plans: ComparedPlan[];
  features: ComparisonFeature[];
  recommendedPlan?: BillingPlan;
  className?: string;
}

function CellValue({ value }: { value: string | boolean }) {
  if (typeof value === "boolean") {
    return value ? (
      <Check className="mx-auto h-4 w-4 text-success" />
    ) : (
      <X className="mx-auto h-4 w-4 text-muted-foreground/40" />
    );
  }
  return <span className="text-sm">{value}</span>;
}

export function PlanComparisonTable({
  plans,
  features,
  recommendedPlan,
  className,
}: PlanComparisonTableProps) {
  return (
    <div className={cn("overflow-x-auto", className)}>
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b border-border">
            <th className="py-3 pr-2 text-left sm:pr-4 font-medium text-muted-foreground">
              Feature
            </th>
            {plans.map(({ id, name }) => (
              <th
                key={id}
                className={cn(
                  "px-1.5 py-3 text-center sm:px-4 font-semibold",
                  id === recommendedPlan
                    ? "bg-primary/5 text-primary dark:bg-primary/10"
                    : "text-foreground",
                )}
              >
                {name}
                {id === recommendedPlan && (
                  <div className="mt-0.5 text-[10px] font-normal text-primary">Recommended</div>
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {features.map((f) => (
            <tr key={f.label} className="border-b border-border/50">
              <td className="py-2.5 pr-2 text-foreground sm:pr-4">{f.label}</td>
              {plans.map(({ id }) => (
                <td
                  key={id}
                  className={cn(
                    "px-1.5 py-2.5 text-center sm:px-4",
                    id === recommendedPlan && "bg-primary/5 dark:bg-primary/10",
                  )}
                >
                  <CellValue value={f.values[id]} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
