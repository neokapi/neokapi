import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogFooter,
  DialogTitle,
  DialogDescription,
  Button,
  RowsShape,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { AIModelOption } from "../types/api";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";
import { AIModelList } from "./AIModelList";

export interface AIModelPromptDialogProps {
  open: boolean;
  /** Pre-loaded models for Storybook/tests — skips api.listAIModels(). */
  models?: AIModelOption[];
  /** Fired after the user picks a model and it is persisted as the default. */
  onResolved: () => void;
  onCancel: () => void;
}

/**
 * Run-time prompt shown when a flow's AI step names no provider and no usable
 * default resolves (host.AISetupChooseModel). A provider the recipe names
 * with its key missing goes to AICredentialMissingDialog instead, because a
 * default never overrides it. The user picks a model — model-first,
 * provider inferred — which is persisted as the shared default and the run then
 * proceeds. Cancelling aborts the launch.
 */
export function AIModelPromptDialog({
  open,
  models: propModels,
  onResolved,
  onCancel,
}: AIModelPromptDialogProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const modelsQuery = useQuery({
    queryKey: qk.aiModels(),
    queryFn: () => api.listAIModels(),
    enabled: open && !propModels,
  });
  const models = propModels ?? modelsQuery.data ?? [];

  const pick = async (m: AIModelOption) => {
    setBusy(true);
    setError(null);
    try {
      await api.setDefaultModel(m.model, m.provider);
      onResolved();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o) onCancel();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("Choose an AI model")}</DialogTitle>
          <DialogDescription>
            {t(
              "This flow uses AI, and no model it can run with is set up. Pick one. The provider follows from the model. You can change it later in App settings › AI Models.",
            )}
          </DialogDescription>
        </DialogHeader>
        {error && (
          <p className="text-sm text-destructive" role="alert">
            {error}
          </p>
        )}
        {modelsQuery.isLoading ? (
          <RowsShape look="cards" rows={5} mark="icon" second rowClassName="p-3" />
        ) : (
          <AIModelList models={models} onSelect={(m) => void pick(m)} />
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onCancel} disabled={busy}>
            {t("Cancel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
