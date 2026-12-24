import { Badge, Button, Card } from "@neokapi/ui-primitives";
import type { VoiceProfile } from "./types";
import { MessageSquare, Trash2 } from "../components/icons";

interface VoiceProfileCardProps {
  profile: VoiceProfile;
  onClick: (profile: VoiceProfile) => void;
  onReview?: (profile: VoiceProfile) => void;
  onDelete?: (profile: VoiceProfile) => void;
}

export function VoiceProfileCard({ profile, onClick, onReview, onDelete }: VoiceProfileCardProps) {
  return (
    <Card
      className="cursor-pointer hover:ring-1 hover:ring-primary/30 transition-all"
      onClick={() => onClick(profile)}
    >
      <div className="p-5 space-y-3">
        <div className="flex items-start justify-between">
          <div className="flex-1 min-w-0">
            <h3 className="text-sm font-semibold truncate">{profile.name}</h3>
            {profile.description && (
              <p className="text-xs text-muted-foreground mt-1 line-clamp-2">
                {profile.description}
              </p>
            )}
          </div>
          {(onReview || onDelete) && (
            <div className="flex shrink-0 items-center gap-0.5">
              {onReview && (
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7 text-muted-foreground hover:text-primary"
                  title="Review corrections"
                  aria-label="Review corrections"
                  onClick={(e: React.MouseEvent) => {
                    e.stopPropagation();
                    onReview(profile);
                  }}
                >
                  <MessageSquare className="w-3.5 h-3.5" />
                </Button>
              )}
              {onDelete && (
                <Button
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7 text-muted-foreground hover:text-destructive"
                  title="Delete profile"
                  aria-label="Delete profile"
                  onClick={(e: React.MouseEvent) => {
                    e.stopPropagation();
                    onDelete(profile);
                  }}
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </Button>
              )}
            </div>
          )}
        </div>

        <div className="flex flex-wrap gap-1">
          {profile.tone.personality?.slice(0, 3).map((tag) => (
            <Badge key={tag} variant="secondary" className="text-[10px]">
              {tag}
            </Badge>
          ))}
          {profile.tone.formality && (
            <Badge variant="outline" className="text-[10px]">
              {profile.tone.formality}
            </Badge>
          )}
        </div>

        <div className="flex items-center justify-between text-[10px] text-muted-foreground">
          <span>v{profile.version}</span>
          <span>
            {(profile.style.prohibited_patterns?.length ?? 0) +
              (profile.style.required_patterns?.length ?? 0)}{" "}
            pattern rules
          </span>
        </div>
      </div>
    </Card>
  );
}
