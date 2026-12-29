import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  VoiceBindingSelect,
} from "@neokapi/ui-primitives";
import { useState, useEffect } from "react";
import type { StreamInfo } from "../types/api";
import type { VoiceProfile } from "../voice/types";
import { VOICE_PROFILE_KEY, voiceProfileOptions } from "../voice/binding";

export interface StreamEditDialogProps {
  stream: StreamInfo | null;
  onSubmit: (data: { description: string; properties?: Record<string, string> }) => void;
  onClose: () => void;
  open: boolean;
  /** Workspace voice profiles; when non-empty the dialog offers a voice picker. */
  voiceProfiles?: VoiceProfile[];
}

export function StreamEditDialog({
  stream,
  onSubmit,
  onClose,
  open,
  voiceProfiles,
}: StreamEditDialogProps) {
  const [description, setDescription] = useState("");
  const [voiceProfileId, setVoiceProfileId] = useState("");

  const showVoicePicker = !!voiceProfiles && voiceProfiles.length > 0;

  useEffect(() => {
    if (stream && open) {
      setDescription(stream.description);
      setVoiceProfileId(stream.properties?.[VOICE_PROFILE_KEY] ?? "");
    }
  }, [stream, open]);

  const handleSubmit = () => {
    onSubmit({
      description: description.trim(),
      // Always send the binding when the picker is shown so clearing back to
      // "Inherit" persists (the server merges properties key-by-key).
      ...(showVoicePicker ? { properties: { [VOICE_PROFILE_KEY]: voiceProfileId } } : {}),
    });
  };

  const handleOpenChange = (v: boolean) => {
    if (!v) onClose();
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        className="sm:max-w-[480px]"
        onInteractOutside={(e: Event) => e.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle>Edit Stream · {stream?.name}</DialogTitle>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-2">
          <div>
            <Label className="text-muted-foreground">Description</Label>
            <Input
              value={description}
              onChange={(e: React.ChangeEvent<HTMLInputElement>) => setDescription(e.target.value)}
              placeholder="What is this stream for?"
              autoFocus
              className="mt-1"
            />
          </div>

          <p className="text-sm text-muted-foreground">
            Everyone who can open this project can see this stream.
          </p>

          {showVoicePicker && (
            <VoiceBindingSelect
              label="Voice"
              value={voiceProfileId || undefined}
              onChange={(next) => setVoiceProfileId(next ?? "")}
              options={voiceProfileOptions(voiceProfiles)}
              inheritLabel="Inherit (project)"
              help={t("Overrides the project voice for content in this stream")}
              className="w-full max-w-none"
            />
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={handleSubmit}>Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
