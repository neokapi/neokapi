import { MessageSquareText } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { LayerCard } from "./LayerCard";

/**
 * What the developer wrote about the unit in its document, such as the comment
 * above an Android string. An AI translation was made with this note, so the
 * reviewer gets it as well. The card is left out when there is no note.
 */
export interface NoteCardProps {
  note?: string;
  testId?: string;
  className?: string;
}

export function NoteCard({ note, testId, className }: NoteCardProps) {
  if (!note) return null;
  return (
    <LayerCard
      title={t("Developer's note")}
      icon={
        <MessageSquareText
          size={12}
          className="mt-0.5 shrink-0 text-muted-foreground"
          aria-hidden
        />
      }
      collapsible={false}
      dataSlot="review-note"
      testId={testId}
      className={className}
    >
      <p className="whitespace-pre-line" translate="no">
        {note}
      </p>
    </LayerCard>
  );
}
