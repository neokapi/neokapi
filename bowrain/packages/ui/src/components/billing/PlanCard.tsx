import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  cn,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Check, X } from "lucide-react";

export interface PlanFeature {
  label: string;
  included: boolean;
}

export interface PlanCardProps {
  name: string;
  /** Absent while it could not be read. */
  price?: string;
  period?: string;
  description?: string;
  credits: string;
  features: PlanFeature[];
  /** The suggested plan. Its button is the main one of the page. */
  recommended?: boolean;
  current?: boolean;
  ctaLabel?: string;
  disabled?: boolean;
  onSelect?: () => void;
  className?: string;
}

/** One plan with its price, what is in it, and the button that selects it. */
export function PlanCard({
  name,
  price,
  period,
  description,
  credits,
  features,
  recommended = false,
  current = false,
  ctaLabel,
  disabled = false,
  onSelect,
  className,
}: PlanCardProps) {
  return (
    <Card
      data-testid="plan-card"
      className={cn(
        "relative flex flex-col overflow-visible",
        recommended && "ring-2 ring-primary",
        className,
      )}
    >
      {recommended && (
        <div className="absolute -top-3 left-1/2 -translate-x-1/2 rounded-full bg-primary px-3 py-0.5 text-xs font-semibold text-primary-foreground">
          Recommended
        </div>
      )}
      <CardHeader>
        <CardTitle className="text-lg">{name}</CardTitle>
        {description && <CardDescription>{description}</CardDescription>}
      </CardHeader>
      <CardContent className="flex-1 space-y-4">
        {price && (
          <div>
            <span className="text-3xl font-bold text-foreground tabular-nums">{price}</span>
            {period && <span className="ml-1 text-sm text-muted-foreground">{period}</span>}
          </div>
        )}
        <div className="text-sm font-medium">{credits}</div>
        <ul className="space-y-2">
          {features.map((f) => (
            <li key={f.label} className="flex items-start gap-2 text-sm">
              {f.included ? (
                <Check aria-hidden className="mt-0.5 h-4 w-4 shrink-0 text-success" />
              ) : (
                <X aria-hidden className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground/40" />
              )}
              <span className={f.included ? "text-foreground" : "text-muted-foreground"}>
                {!f.included && <span className="sr-only">{t("Not included:")} </span>}
                {f.label}
              </span>
            </li>
          ))}
        </ul>
      </CardContent>
      <CardFooter>
        <Button
          className="w-full"
          variant={recommended && !current ? "default" : "outline"}
          disabled={current || disabled}
          onClick={onSelect}
        >
          {current ? t("Current plan") : (ctaLabel ?? t("Select"))}
        </Button>
      </CardFooter>
    </Card>
  );
}
