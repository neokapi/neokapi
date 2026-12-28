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

export interface HandOverDialogProps {
  /** The person who becomes the owner. */
  name: string;
  open: boolean;
  pending: boolean;
  onConfirm: () => void;
  onClose: () => void;
}

/** The roles of both people after a workspace has another owner, before it is confirmed. */
export function HandOverDialog({ name, open, pending, onConfirm, onClose }: HandOverDialogProps) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && !pending && onClose()}>
      <DialogContent className="sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>{t("Hand over the workspace to {name}?", { name })}</DialogTitle>
          <DialogDescription>
            {t("On this plan, the owner is the only editor. Both roles change at the same time.")}
          </DialogDescription>
        </DialogHeader>
        <dl className="divide-y divide-border/50 rounded-md border border-border/50 text-sm">
          <RoleAfter
            who={name}
            role={t("Owner")}
            means={t("Manages the members and the plan, and changes the voice and the terms.")}
          />
          <RoleAfter
            who={t("You")}
            role={t("Member")}
            means={t("In a project where you are an admin or an editor, you become a developer.")}
          />
        </dl>
        <p className="text-sm text-muted-foreground">
          {t("Only {name} can make you the owner again.", { name })}
        </p>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={pending}>
            {t("Cancel")}
          </Button>
          <Button onClick={onConfirm} disabled={pending}>
            {t("Hand over")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RoleAfter({ who, role, means }: { who: string; role: string; means: string }) {
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-0.5 px-3 py-2">
      <dt className="truncate font-medium">{who}</dt>
      <dd>{role}</dd>
      <dd className="col-span-2 text-xs text-muted-foreground">{means}</dd>
    </div>
  );
}
