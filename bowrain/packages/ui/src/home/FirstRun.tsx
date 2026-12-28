import { useCallback, useState, type DragEvent } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, Card, CardContent, PageContainer, PageHeader, cn } from "@neokapi/ui-primitives";
import { FolderOpen, Plus, Sparkles, Upload, UserPlus } from "../components/icons";
import { StarterPromptCard } from "../components/StarterPromptCard";

export interface FirstRunProps {
  workspaceName?: string;
  /** The server's address, for the prompt to copy. */
  serverUrl?: string;
  /** How many dropped files wait for the project they go into. */
  pendingFileCount: number;
  onStartCreate: () => void;
  onDropFiles: (files: File[]) => void;
  onCreateSampleProject?: () => void;
  /** Opens the context scan, where the server runs one. */
  onScanVoice?: () => void;
  onInviteTeam?: () => void;
}

/** Home in a workspace that has no project yet: the ways to start. */
export function FirstRun({
  workspaceName,
  serverUrl,
  pendingFileCount,
  onStartCreate,
  onDropFiles,
  onCreateSampleProject,
  onScanVoice,
  onInviteTeam,
}: FirstRunProps) {
  const [dragActive, setDragActive] = useState(false);

  const handleDrop = useCallback(
    (e: DragEvent<HTMLDivElement>) => {
      e.preventDefault();
      setDragActive(false);
      const files = Array.from(e.dataTransfer?.files ?? []);
      if (files.length > 0) onDropFiles(files);
    },
    [onDropFiles],
  );

  return (
    <PageContainer width="wide" data-testid="empty-projects">
      <PageHeader
        variant="hero"
        eyebrow={workspaceName}
        title="Set up your workspace"
        subtitle="Start with your AI assistant, with your files, or with your team."
      />

      {/* Hero card: assistant-driven starter pack */}
      <StarterPromptCard
        className="mb-5"
        workspaceName={workspaceName}
        serverUrl={serverUrl}
        footer={
          onScanVoice && (
            <p className="mt-4 text-sm text-muted-foreground">
              No assistant at hand?{" "}
              <button
                type="button"
                onClick={onScanVoice}
                data-testid="onboarding-scan-brand"
                className="cursor-pointer border-none bg-transparent p-0 font-medium text-foreground underline underline-offset-2 hover:text-primary"
              >
                Run the hosted context scan
              </button>{" "}
              instead.
            </p>
          )
        }
      />

      {/* Second row: project + team */}
      <div className="grid gap-5 sm:grid-cols-2">
        <Card className="flex min-h-[300px] flex-col">
          <CardContent className="flex flex-1 flex-col px-6 py-6">
            <div className="mb-3 flex items-center gap-3">
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary/10">
                <FolderOpen className="h-5 w-5 text-primary" />
              </div>
              <h3 className="text-base font-semibold">Create or import a project</h3>
            </div>
            <p className="mb-5 text-sm leading-relaxed text-muted-foreground">
              A project contains your files, languages, and translation state. Create one, then add
              JSON, XLIFF, PO, Office documents, or any other supported format.
            </p>
            <div
              data-testid="onboarding-dropzone"
              onDragOver={(e) => {
                e.preventDefault();
                setDragActive(true);
              }}
              onDragLeave={() => setDragActive(false)}
              onDrop={handleDrop}
              className={cn(
                "mb-5 rounded-lg border border-dashed px-4 py-5 text-center text-xs transition-colors",
                dragActive
                  ? "border-primary bg-primary/5 text-foreground"
                  : "border-border text-muted-foreground",
              )}
            >
              <Upload className="mx-auto mb-1.5 h-4 w-4" />
              {pendingFileCount > 0 ? (
                <span>
                  {t(
                    "{count, plural, one {# file ready to import, added right after the project is created} other {# files ready to import, added right after the project is created}}",
                    { count: pendingFileCount },
                  )}
                </span>
              ) : (
                <span>Drop files here. They are imported right after the project is created</span>
              )}
            </div>
            <div className="mt-auto">
              <Button onClick={onStartCreate} data-testid="onboarding-create-btn">
                <Plus className="mr-1.5 h-4 w-4" />
                Create project
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card className="flex min-h-[300px] flex-col">
          <CardContent className="flex flex-1 flex-col px-6 py-6">
            <div className="mb-3 flex items-center gap-3">
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary/10">
                <UserPlus className="h-5 w-5 text-primary" />
              </div>
              <h3 className="text-base font-semibold">Invite your team</h3>
            </div>
            <p className="mb-5 text-sm leading-relaxed text-muted-foreground">
              Reviewers and translators share the projects, the review queue, the terms and the
              voice. You invite them by email.
            </p>
            {onInviteTeam && (
              <div className="mt-auto">
                <Button
                  variant="outline"
                  onClick={onInviteTeam}
                  data-testid="onboarding-invite-btn"
                >
                  <UserPlus className="mr-1.5 h-4 w-4" />
                  Invite members
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Low-emphasis exit: sample project */}
      {onCreateSampleProject && (
        <div className="mt-8 flex justify-center">
          <button
            type="button"
            onClick={onCreateSampleProject}
            className="flex items-center gap-1.5 text-xs text-muted-foreground transition-colors hover:text-foreground"
          >
            <Sparkles className="w-3 h-3" />
            Or try a sample project to explore Bowrain
          </button>
        </div>
      )}
    </PageContainer>
  );
}
