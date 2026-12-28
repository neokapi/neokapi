// The end of a list that has more rows: a button to load them, with a spinner
// in its place while they load.

import { Loader2 } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";

export function MoreRows({
  loading,
  onMore,
  className,
}: {
  loading?: boolean;
  onMore: () => void;
  className?: string;
}) {
  return (
    <Button
      size="sm"
      variant="ghost"
      data-slot="more-rows"
      disabled={loading}
      aria-busy={loading || undefined}
      onClick={onMore}
      className={className}
    >
      {loading ? (
        <>
          <Loader2 aria-hidden className="motion-safe:animate-spin" />
          <span className="sr-only">{t("Loading more")}</span>
        </>
      ) : (
        t("Show more")
      )}
    </Button>
  );
}
