// What each page of Bowrain shows while it loads for the first time. A route
// draws the skeleton of its page while the code of the page loads. The page then
// draws the same shape in the place of its content while the content loads, so
// one picture stays until the content is there. The rule is in
// packages/ui/docs/page-patterns.md, section Loading.

import type { ReactNode } from "react";
import {
  Card,
  DetailShape,
  DocumentShape,
  FieldsShape,
  LinesShape,
  ListDetailShape,
  LoadingFrame,
  PageContainer,
  PageHeaderShape,
  RowsShape,
  SearchShape,
  Skeleton,
  TableShape,
  TextShape,
} from "@neokapi/ui-primitives";
import { ContextExplorerShape, MapShape } from "@neokapi/context-explorer";
import {
  DocumentChecksShape,
  DocumentsTableShape,
  KeptRulesShape,
  NeedsYouShape,
  ReviewShape,
} from "@neokapi/project-screens";

/** A section: its heading, then its content. */
function SectionShape({ children }: { children: ReactNode }) {
  return (
    <div className="space-y-2">
      <TextShape size="xs" className="w-24" />
      {children}
    </div>
  );
}

// ── Home and what changed ───────────────────────────────────────────────────

/** How each language or project stands, as rows with a bar. */
export function StandingShape({ rows = 3 }: { rows?: number }) {
  return (
    <LoadingFrame className="divide-y divide-border/60 rounded-xl border bg-card">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="space-y-1.5 px-4 py-3">
          <div className="flex items-center justify-between gap-2">
            <TextShape className="w-24" />
            <Skeleton className="h-3 w-16" />
          </div>
          <Skeleton className="h-1.5 w-full rounded-full" />
        </div>
      ))}
    </LoadingFrame>
  );
}

/** The cards of what changed, under the heading of their day. */
export function FeedShape({ cards = 4 }: { cards?: number }) {
  return (
    <LoadingFrame className="space-y-2.5">
      <TextShape className="w-16" />
      {Array.from({ length: cards }, (_, i) => (
        <div key={i} className="flex gap-3 rounded-2xl border border-border bg-card p-4 shadow-sm">
          <Skeleton className="size-9 shrink-0 rounded-full" />
          <div className="min-w-0 flex-1">
            <TextShape className="w-1/2" />
            <TextShape size="xs" className="w-1/4" />
            <LinesShape lines={2} className="mt-2" />
          </div>
        </div>
      ))}
    </LoadingFrame>
  );
}

/** Home: what waits, what changed, and beside them how the translations stand. */
export function HomeSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape />
        <div className="grid gap-x-10 gap-y-8 lg:grid-cols-[minmax(0,1fr)_21rem] lg:grid-rows-[auto_1fr]">
          <SectionShape>
            <NeedsYouShape />
          </SectionShape>
          <div className="min-w-0 lg:col-start-2 lg:row-span-2 lg:row-start-1">
            <SectionShape>
              <StandingShape />
            </SectionShape>
          </div>
          <div className="space-y-3">
            <div className="flex min-h-8 items-center">
              <TextShape size="xs" className="w-24" />
            </div>
            <FeedShape />
          </div>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The texts of one entry of what changed. */
export function FeedTextsShape() {
  return <RowsShape look="card" rows={6} second />;
}

/** The page of one entry of what changed. */
export function FeedEntrySkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <div className="mx-auto flex w-full max-w-2xl flex-col gap-3">
          <PageHeaderShape className="mb-0" actions={1} />
          <FeedTextsShape />
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

// ── Review and content ──────────────────────────────────────────────────────

/** Review: the filters, the queue and the item that opens first. */
export function ReviewSkeleton() {
  return <ReviewShape />;
}

/** The projects of a workspace, with how many documents each has. */
export function DocumentsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape className="mb-4" subtitle />
        <DocumentsTableShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** The documents of a project, with the filters above them. */
export function ProjectDocumentsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape className="mb-4" subtitle />
        <div className="mb-3 flex gap-2">
          <Skeleton className="h-8 w-56" />
          <Skeleton className="h-8 w-32" />
        </div>
        <DocumentsTableShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** A document, opened to read. */
export function DocumentSkeleton() {
  return (
    <LoadingFrame className="mx-auto w-full max-w-6xl px-6 pb-6 max-sm:px-3">
      <PageHeaderShape className="mb-4 py-3" actions={1} />
      <div className="flex items-start gap-10">
        <DocumentShape className="min-w-0 max-w-3xl flex-1" />
        <div className="w-72 shrink-0 max-lg:hidden">
          <DocumentChecksShape />
        </div>
      </div>
    </LoadingFrame>
  );
}

/** The texts of a document in two columns, the source and its translation. */
export function EditorRowsShape({ rows = 8 }: { rows?: number }) {
  return (
    <LoadingFrame>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="grid grid-cols-2 gap-4 border-b border-border/30 px-4 py-3">
          <LinesShape lines={2} />
          <LinesShape lines={2} />
        </div>
      ))}
    </LoadingFrame>
  );
}

/** One text in the editor: the source, and the translation under it. */
export function EditorCardShape() {
  return (
    <LoadingFrame className="px-4 pt-12">
      <Card className="gap-5 p-5">
        <TextShape className="w-32" />
        <SectionShape>
          <LinesShape lines={2} />
        </SectionShape>
        <SectionShape>
          <Skeleton className="h-10 w-full" />
        </SectionShape>
      </Card>
    </LoadingFrame>
  );
}

/** The translation editor. */
export function EditorSkeleton() {
  return (
    <LoadingFrame className="h-full">
      <PageContainer width="full" className="px-6 py-5">
        <PageHeaderShape className="mb-3" actions={2} />
        <div className="flex justify-end py-2">
          <Skeleton className="h-8 w-[200px]" />
        </div>
        <Skeleton className="mb-2 h-6 w-full rounded" />
        <EditorCardShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** One run of the drafting: its state, then a row for each language. */
export function RunSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard" className="space-y-4">
        <PageHeaderShape className="mb-4" subtitle />
        <RowsShape look="card" rows={4} trail />
      </PageContainer>
    </LoadingFrame>
  );
}

// ── Context ─────────────────────────────────────────────────────────────────

/** Terms or content memory: the search and its rows, and the selected one beside them. */
export function BrowserShape() {
  return (
    <LoadingFrame className="min-h-[420px] flex-1 overflow-hidden rounded-lg border border-border">
      <ListDetailShape listWidth={320} above={<SearchShape />} />
    </LoadingFrame>
  );
}

/** The page of the terms, and that of the content memory. */
export function BrowserSkeleton() {
  return (
    <LoadingFrame className="h-full">
      <PageContainer width="full" className="px-6 py-5">
        <div className="flex h-full min-h-0 flex-col gap-3">
          <PageHeaderShape className="mb-0 shrink-0" subtitle />
          <BrowserShape />
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The pinned collections, and the selected one beside them. */
export function PinnedShape() {
  return (
    <LoadingFrame className="min-h-[28rem] flex-1 overflow-hidden rounded-xl border bg-card">
      <ListDetailShape />
    </LoadingFrame>
  );
}

/** The page of the pinned collections. */
export function PinnedSkeleton() {
  return (
    <LoadingFrame className="h-full">
      <PageContainer width="full" className="flex h-full min-h-0 flex-col gap-3 px-6 py-5">
        <PageHeaderShape className="mb-0" />
        <PinnedShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** The rules in force in a project. */
export function RulesSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape />
        <SectionShape>
          <KeptRulesShape />
        </SectionShape>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The heading of a page of the context, with the coloured line above it. */
function ContextHeaderShape({ subtitle, actions }: { subtitle?: boolean; actions?: number }) {
  return (
    <div className="pt-2.5">
      <PageHeaderShape subtitle={subtitle} actions={actions} />
    </div>
  );
}

/** Explore for a workspace: the search, and what applies, is there and relates. */
export function ExplorerSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <ContextHeaderShape actions={3} />
        <ContextExplorerShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** Explore for a project, which has the map of the project above the search. */
export function ProjectExplorerSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <ContextHeaderShape actions={3} />
        <div className="flex flex-col gap-8">
          <div className="@container flex flex-col gap-3">
            <TextShape className="w-32" />
            <div className="flex gap-1.5">
              {Array.from({ length: 5 }, (_, i) => (
                <Skeleton key={i} className="h-7 w-20 rounded-full" />
              ))}
            </div>
            <MapShape />
          </div>
          <ContextExplorerShape />
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** Cards in columns, each with a name, a few lines and its marks. */
export function CardsShape({ cards = 3 }: { cards?: number }) {
  return (
    <LoadingFrame className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
      {Array.from({ length: cards }, (_, i) => (
        <Card key={i} className="gap-3 p-5">
          <TextShape size="base" className="w-32" />
          <LinesShape lines={2} />
          <div className="flex gap-2">
            <Skeleton className="h-5 w-14 rounded-full" />
            <Skeleton className="h-5 w-14 rounded-full" />
          </div>
        </Card>
      ))}
    </LoadingFrame>
  );
}

/** The voice profiles of a workspace. */
export function VoiceProfilesSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape actions={3} />
        <div className="space-y-4">
          <Skeleton className="h-9 w-full" />
          <CardsShape />
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** One voice profile, opened to edit: its steps, the fields and the preview. */
export function VoiceProfileSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape className="mb-4" />
        <div className="mb-6 flex gap-2">
          {Array.from({ length: 5 }, (_, i) => (
            <Skeleton key={i} className="h-7 w-20 rounded-full" />
          ))}
        </div>
        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_18rem]">
          <Card className="p-6">
            <FieldsShape rows={3} />
          </Card>
          <Card className="p-5">
            <LinesShape lines={6} />
          </Card>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** Where the voice and the terms apply, as one card for each place. */
export function AppliesSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <ContextHeaderShape subtitle />
        <CardsShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** One place, and what applies to it. */
export function PlaceSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <ContextHeaderShape subtitle />
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {Array.from({ length: 4 }, (_, i) => (
            <Card key={i} className="gap-3 p-5">
              <TextShape size="base" className="w-32" />
              <LinesShape />
            </Card>
          ))}
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** How closely each project keeps to its voice, one row for each project. */
export function ComplianceProjectsShape() {
  return <RowsShape rows={3} mark="icon" trail className="mt-1.5" rowClassName="py-2.5" />;
}

/** The score of one project: the gauge, its parts and how it changed. */
export function ComplianceScoreShape() {
  return (
    <LoadingFrame className="grid gap-6 lg:grid-cols-12">
      <div className="flex justify-center lg:col-span-3">
        <Skeleton className="size-[132px] rounded-full" />
      </div>
      <LinesShape lines={5} className="lg:col-span-4" />
      <Skeleton className="h-36 lg:col-span-5" />
    </LoadingFrame>
  );
}

/** The page of the voice scores. */
export function ComplianceSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <ContextHeaderShape subtitle />
        <div className="space-y-8">
          <SectionShape>
            <ComplianceProjectsShape />
          </SectionShape>
          <SectionShape>
            <ComplianceScoreShape />
          </SectionShape>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** A narrow page with one form, such as the start of a scan. */
export function FormSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="narrow">
        <PageHeaderShape subtitle />
        <Card className="p-6">
          <FieldsShape rows={3} />
        </Card>
      </PageContainer>
    </LoadingFrame>
  );
}

// ── Settings ────────────────────────────────────────────────────────────────

/** Rows of a settings page in their card. */
export function SettingsRowsShape({ rows = 2, mark }: { rows?: number; mark?: "avatar" }) {
  return <RowsShape look="card" rows={rows} mark={mark} trail rowClassName="min-h-12 py-2" />;
}

/** A table of a settings page, in its card. */
export function SettingsTableShape({ columns, rows = 3 }: { columns: number; rows?: number }) {
  return <TableShape columns={columns} rows={rows} padded />;
}

/** A settings page of cards with fields. */
export function SettingsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape />
        <div className="flex flex-col gap-8">
          <Card className="px-6 py-3">
            <FieldsShape />
          </Card>
          <SectionShape>
            <SettingsRowsShape />
          </SectionShape>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** A settings page of lists, such as the people of a workspace or its connections. */
export function SettingsListSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape />
        <div className="flex flex-col gap-8">
          <SectionShape>
            <SettingsRowsShape />
          </SectionShape>
          <SectionShape>
            <SettingsRowsShape />
          </SectionShape>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The people of a project, in a table. */
export function ProjectPeopleSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape actions={1} />
        <SectionShape>
          <Card className="p-4">
            <SettingsTableShape columns={5} rows={2} />
          </Card>
        </SectionShape>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The connections of a project. */
export function ConnectionsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape actions={1} />
        <ConnectionsShape />
      </PageContainer>
    </LoadingFrame>
  );
}

/** The projects in the archive. */
export function ArchivedProjectsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape />
        <SettingsRowsShape rows={1} />
      </PageContainer>
    </LoadingFrame>
  );
}

/** A settings page with one table, such as the roles. */
export function SettingsTableSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="standard">
        <PageHeaderShape actions={1} />
        <Card className="p-4">
          <SettingsTableShape columns={4} rows={6} />
        </Card>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The connections of a project, one card for each. */
export function ConnectionsShape() {
  return (
    <LoadingFrame className="flex flex-col gap-3">
      {Array.from({ length: 2 }, (_, i) => (
        <Card key={i} className="gap-1 p-4">
          <div className="flex items-center justify-between gap-3">
            <TextShape className="w-40" />
            <Skeleton className="h-8 w-24" />
          </div>
          <TextShape size="xs" className="w-56" />
        </Card>
      ))}
    </LoadingFrame>
  );
}

/** Rows in a card of their own, such as the rules of the automations. */
export function RowCardsShape({ rows = 3 }: { rows?: number }) {
  return (
    <LoadingFrame className="space-y-2">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex items-center gap-4 rounded-md border px-4 py-3">
          <div className="min-w-0 flex-1">
            <TextShape className="w-1/3" />
            <TextShape size="xs" className="w-1/4" />
          </div>
          <Skeleton className="h-3 w-12" />
        </div>
      ))}
    </LoadingFrame>
  );
}

/** A page with one card in the middle, before and after signing in. */
export function CenteredCardShape() {
  return (
    <LoadingFrame className="w-full max-w-md">
      <Card>
        <div className="flex flex-col items-center gap-2 px-4">
          <Skeleton className="size-12 rounded-full" />
          <TextShape size="xl" className="w-40" />
          <TextShape className="w-64" />
        </div>
        <div className="px-4">
          <Skeleton className="h-10 w-full" />
        </div>
      </Card>
    </LoadingFrame>
  );
}

/** The entries of the audit log. */
export function AuditEntriesShape() {
  return <RowsShape rows={8} mark="avatar" second trail rowClassName="px-5 py-3" />;
}

/** The audit log: its filters, then its entries. */
export function AuditLogSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape />
        <Card className="mb-4 p-4">
          <div className="flex items-center gap-2">
            <Skeleton className="h-8 w-20" />
            <Skeleton className="h-8 flex-1" />
          </div>
        </Card>
        <Card className="overflow-hidden p-0">
          <AuditEntriesShape />
        </Card>
      </PageContainer>
    </LoadingFrame>
  );
}

/** The runs of the automations as cards, and the selected one beside them. */
export function AutomationRunsShape() {
  return (
    <LoadingFrame className="flex h-full min-h-0 gap-4">
      <div className="w-full shrink-0 space-y-2 md:w-[320px]">
        <div className="mb-2">
          <TextShape className="w-32" />
        </div>
        {Array.from({ length: 4 }, (_, i) => (
          <Card key={i} className="gap-0 p-3">
            <div className="mb-1 flex items-center justify-between">
              <Skeleton className="h-4 w-14 rounded-full" />
              <Skeleton className="h-2.5 w-16" />
            </div>
            <TextShape size="xs" className="w-2/3" />
            <TextShape size="xs" className="w-1/3" />
          </Card>
        ))}
      </div>
      <div className="min-w-0 flex-1 max-md:hidden">
        <DetailShape actions={0} />
      </div>
    </LoadingFrame>
  );
}

/** The automations of a project: the tabs, and the runs under them. */
export function AutomationsSkeleton() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <PageHeaderShape actions={1} />
        <div className="flex flex-col gap-8">
          <div className="flex h-9 items-center gap-6 border-b border-border">
            {["w-10", "w-10", "w-12"].map((width, i) => (
              <Skeleton key={i} className={`h-3 ${width}`} />
            ))}
          </div>
          <AutomationRunsShape />
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}
