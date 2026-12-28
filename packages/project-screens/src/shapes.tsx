// What the shared screens show while they load for the first time. A host draws
// the same shape while the code of the screen loads, so the page does not change
// until its content is there.

import {
  ListDetailShape,
  LoadingFrame,
  PageContainer,
  PageHeaderShape,
  RowsShape,
  Skeleton,
  TableShape,
  TextShape,
} from "@neokapi/ui-primitives";

/** The rows of what waits, in their card. The heading above them is not part of it. */
export function NeedsYouShape() {
  return <RowsShape look="card" rows={2} trail rowClassName="min-h-12 py-2" />;
}

/** The row of filters above the review queue. */
export function ReviewFiltersShape() {
  return (
    <LoadingFrame className="flex shrink-0 items-center gap-1.5 px-6 py-1 pb-3">
      {["w-14", "w-28", "w-28", "w-24"].map((width, i) => (
        <Skeleton key={i} className={`h-8 rounded-full ${width}`} />
      ))}
      <Skeleton className="ml-2 h-8 w-52" />
    </LoadingFrame>
  );
}

/** The review queue, and the item that opens first beside it. */
export function ReviewQueueShape() {
  return (
    <ListDetailShape
      listWidth={340}
      above={
        <div className="px-4 pt-2.5">
          <TextShape size="xs" className="w-32" />
        </div>
      }
    />
  );
}

/** The whole review page. */
export function ReviewShape() {
  return (
    <LoadingFrame className="flex h-full min-h-0 flex-col">
      <PageHeaderShape className="mb-0 shrink-0 px-6 pt-5 pb-3" />
      <ReviewFiltersShape />
      <div className="min-h-0 flex-1 border-t border-border">
        <ReviewQueueShape />
      </div>
    </LoadingFrame>
  );
}

/** The documents of a project, one column for each of its languages. */
export function DocumentsTableShape({ languages = 2 }: { languages?: number }) {
  return <TableShape columns={2 + Math.min(languages, 5)} />;
}

/** The rules in force, under their heading. */
export function KeptRulesShape() {
  return <RowsShape rows={5} mark="icon" second />;
}

/** What stands beside a document: its findings, then the rules at its place. */
export function DocumentChecksShape() {
  return (
    <LoadingFrame className="space-y-6">
      <div className="space-y-2">
        <TextShape size="xs" className="w-20" />
        <TextShape className="w-4/5" />
      </div>
      <div className="space-y-2">
        <TextShape size="xs" className="w-20" />
        <RowsShape rows={3} mark="icon" second />
      </div>
    </LoadingFrame>
  );
}

/** The questions about suggestions, and the one that is open beside them. */
export function DecideShape() {
  return (
    <LoadingFrame className="flex h-full min-h-0 flex-col">
      <PageHeaderShape className="mb-0 shrink-0 px-6 pt-5 pb-3" subtitle />
      <div className="min-h-0 flex-1 border-t border-border">
        <ListDetailShape />
      </div>
    </LoadingFrame>
  );
}

/** The Overview of a project: its counts, then its suggestions beside its files. */
export function OverviewShape() {
  return (
    <LoadingFrame>
      <PageContainer width="wide">
        <div className="space-y-8">
          <div className="flex flex-col gap-5">
            <PageHeaderShape className="mb-0" subtitle />
            <div className="flex gap-7">
              {["w-16", "w-20", "w-16", "w-20"].map((width, i) => (
                <TextShape key={i} size="xl" className={width} />
              ))}
            </div>
          </div>
          <div className="grid gap-8 xl:grid-cols-2 xl:items-start">
            {[0, 1].map((i) => (
              <div key={i} className="space-y-2">
                <TextShape size="xs" className="w-24" />
                <RowsShape rows={5} trail />
              </div>
            ))}
          </div>
        </div>
      </PageContainer>
    </LoadingFrame>
  );
}
