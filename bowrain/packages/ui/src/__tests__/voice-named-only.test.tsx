import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ApiAdapter } from "../api/adapter";
import { ApiProvider } from "../context/ApiContext";
import { BreadcrumbProvider } from "../context/BreadcrumbContext";
import type { VoiceProfile } from "../voice/types";
import { VoicePreview } from "../voice/VoicePreview";
import { VoiceProfileEditor } from "../voice/VoiceProfileEditor";
import { VoiceProfileList } from "../voice/VoiceProfileList";
import { VoiceProfileWizard } from "../voice/VoiceProfileWizard";

// What a server of 1.4.0 answers for a voice file with nothing but a name: the
// settings are empty, and the lists the file leaves out are null.
const named = {
  id: "named-only",
  name: "Named only",
  tone: { personality: null, formality: "", emotion: "", humor: "" },
  style: { active_voice: false, sentence_length: "", person_pov: "", contractions: "" },
  examples: null,
  workspace_id: "ws-1",
  version: 1,
  created_at: "2026-12-24T00:00:00Z",
  updated_at: "2026-12-24T00:00:00Z",
} as unknown as VoiceProfile;

describe("a voice with nothing but a name", () => {
  it("stands in the list, with no empty badge", () => {
    render(
      <BreadcrumbProvider>
        <VoiceProfileList
          profiles={[named]}
          onSelect={vi.fn()}
          onCreate={vi.fn()}
          onDelete={vi.fn()}
        />
      </BreadcrumbProvider>,
    );

    const card = screen.getByText("Named only").closest("[data-slot='card']");
    expect(card).toHaveTextContent(/v1.*0 pattern rules/);
    expect(card!.querySelectorAll("[data-slot='badge']")).toHaveLength(0);
  });

  it("opens, takes a first trait, and is saved with it", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    const api = { getKnownLocales: vi.fn().mockResolvedValue([]) } as unknown as ApiAdapter;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ApiProvider adapter={api}>
          <VoiceProfileWizard profile={named} onSave={onSave} onCancel={vi.fn()} />
        </ApiProvider>
      </QueryClientProvider>,
    );

    expect(screen.getByLabelText("Name")).toHaveValue("Named only");
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "professional" }));
    for (let step = 0; step < 4; step++) {
      await user.click(screen.getByRole("button", { name: "Next" }));
    }
    await user.click(screen.getByRole("button", { name: /Save/ }));

    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0]).toMatchObject({
      name: "Named only",
      tone: { personality: ["professional"] },
      examples: [],
      locales: {},
    });
  });

  it("opens in the one-page editor", () => {
    render(<VoiceProfileEditor profile={named} onSave={vi.fn()} onCancel={vi.fn()} />);

    expect(screen.getByDisplayValue("Named only")).toBeInTheDocument();
  });

  it("is previewed without a point of view it does not state", () => {
    render(<VoicePreview tone={named.tone} style={named.style} />);

    expect(screen.getByText("Voice Preview")).toBeInTheDocument();
    expect(screen.queryByText("They")).not.toBeInTheDocument();
  });
});
