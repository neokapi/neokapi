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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  VoiceBindingSelect,
} from "@neokapi/ui-primitives";
import { useState, useEffect } from "react";
import type { StreamInfo } from "../types/api";
import type { VoiceProfile } from "../voice/types";
import { VOICE_PROFILE_KEY, voiceProfileOptions } from "../voice/binding";

export interface StreamCreateDialogProps {
  /** Existing streams for parent selection. */
  streams: StreamInfo[];
  /** Called when the user submits the form. */
  onSubmit: (data: {
    name: string;
    parent: string;
    description: string;
    properties?: Record<string, string>;
  }) => void;
  /** Called to close the dialog. */
  onClose: () => void;
  /** Whether the dialog is open. */
  open: boolean;
  /** Workspace voice profiles; when non-empty the dialog offers a voice picker. */
  voiceProfiles?: VoiceProfile[];
}

/** Modal dialog for creating a new stream. */
export function StreamCreateDialog({
  streams,
  onSubmit,
  onClose,
  open,
  voiceProfiles,
}: StreamCreateDialogProps) {
  const [name, setName] = useState("");
  const [parent, setParent] = useState("");
  const [description, setDescription] = useState("");
  const [voiceProfileId, setVoiceProfileId] = useState("");

  const showVoicePicker = !!voiceProfiles && voiceProfiles.length > 0;

  // Set parent to a sensible default when dialog opens or streams change
  useEffect(() => {
    if (open) {
      const parentStreams = streams.filter((s) => !s.archived);
      const mainStream = parentStreams.find((s) => s.name === "main");
      setParent(mainStream?.name ?? parentStreams[0]?.name ?? "");
    }
  }, [open, streams]);

  const handleSubmit = () => {
    if (!name.trim() || !parent) return;
    onSubmit({
      name: name.trim(),
      parent,
      description: description.trim(),
      // Only bind a voice at creation when one is picked; the server merges
      // properties, so an omitted map simply inherits from the project.
      ...(showVoicePicker && voiceProfileId
        ? { properties: { [VOICE_PROFILE_KEY]: voiceProfileId } }
        : {}),
    });
    resetForm();
  };

  const resetForm = () => {
    setName("");
    setParent(streams[0]?.name ?? "");
    setDescription("");
    setVoiceProfileId("");
  };

  const handleOpenChange = (v: boolean) => {
    if (!v) {
      resetForm();
      onClose();
    }
  };

  const parentStreams = streams.filter((s) => !s.archived);

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        className="sm:max-w-[480px]"
        onInteractOutside={(e: Event) => e.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle>Create Stream</DialogTitle>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-2">
          <div>
            <Label className="text-muted-foreground">Name</Label>
            <Input
              value={name}
              onChange={(e: React.ChangeEvent<HTMLInputElement>) => setName(e.target.value)}
              placeholder="feature/translations"
              autoFocus
              className="mt-1"
            />
          </div>

          <div>
            <Label className="text-muted-foreground">Parent Stream</Label>
            <Select value={parent} onValueChange={setParent}>
              <SelectTrigger className="mt-1">
                <SelectValue placeholder="Select parent stream" />
              </SelectTrigger>
              <SelectContent>
                {parentStreams.map((s) => (
                  <SelectItem key={s.name} value={s.name}>
                    {s.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <p className="text-sm text-muted-foreground">
            Everyone who can open this project can see this stream.
          </p>

          <div>
            <Label className="text-muted-foreground">Description</Label>
            <Input
              value={description}
              onChange={(e: React.ChangeEvent<HTMLInputElement>) => setDescription(e.target.value)}
              placeholder="Optional description"
              className="mt-1"
            />
          </div>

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
          <Button variant="outline" onClick={() => handleOpenChange(false)}>
            Cancel
          </Button>
          <Button onClick={handleSubmit} disabled={!name.trim() || !parent}>
            Create
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
