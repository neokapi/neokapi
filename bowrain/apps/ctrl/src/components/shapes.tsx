import {
  Card,
  CardContent,
  CardHeader,
  FieldsShape,
  LoadingFrame,
  RowsShape,
  Skeleton,
  TableShape,
  TextShape,
} from "@neokapi/ui";

/** A table in a frame, as each list of this site has it. */
export function ListTableShape({ columns, rows = 8 }: { columns: number; rows?: number }) {
  return (
    <div className="rounded-lg border">
      <TableShape columns={columns} rows={rows} padded />
    </div>
  );
}

function FigureShape() {
  return (
    <div className="rounded-lg border p-4">
      <TextShape className="w-20" />
      <TextShape size="xl" className="mt-1 w-16" />
    </div>
  );
}

/** The figures of the dashboard and the table below them. */
export function MetricsShape() {
  return (
    <LoadingFrame className="space-y-6">
      <div className="grid grid-cols-3 gap-4">
        {Array.from({ length: 5 }, (_, i) => (
          <FigureShape key={i} />
        ))}
      </div>
      <ListTableShape columns={5} rows={5} />
    </LoadingFrame>
  );
}

/** The cards of the platform settings. */
export function PlatformShape() {
  return (
    <LoadingFrame className="flex flex-col gap-6">
      {[5, 1, 1, 3].map((rows, i) => (
        <Card key={i}>
          <CardHeader>
            <TextShape className="w-40" />
            <TextShape size="xs" className="w-3/4" />
          </CardHeader>
          <CardContent>
            <FieldsShape rows={rows} />
          </CardContent>
        </Card>
      ))}
    </LoadingFrame>
  );
}

/** The services of the health page, each with its components. */
export function ServicesShape() {
  return (
    <LoadingFrame className="space-y-6">
      {[5, 4].map((rows) => (
        <Card key={rows}>
          <CardHeader className="flex flex-row items-center justify-between">
            <TextShape className="w-24" />
            <Skeleton className="h-5 w-12 rounded-full" />
          </CardHeader>
          <CardContent>
            <RowsShape rows={rows} trail />
          </CardContent>
        </Card>
      ))}
    </LoadingFrame>
  );
}

/** One workspace: its name, its figures, the tabs and the members. */
export function WorkspaceDetailShape() {
  return (
    <LoadingFrame className="space-y-6">
      <div className="flex items-center justify-between">
        <div className="space-y-1">
          <TextShape size="xl" className="w-48" />
          <TextShape className="w-56" />
        </div>
        <div className="flex items-center gap-2">
          <Skeleton className="h-8 w-28" />
          <Skeleton className="h-8 w-36" />
        </div>
      </div>
      <div className="grid grid-cols-4 gap-4">
        {Array.from({ length: 4 }, (_, i) => (
          <FigureShape key={i} />
        ))}
      </div>
      <Skeleton className="h-9 w-96" />
      <div className="rounded-lg border">
        <div className="border-b p-4">
          <TextShape className="w-20" />
        </div>
        <RowsShape rows={3} second trail rowClassName="px-4 py-3" />
      </div>
    </LoadingFrame>
  );
}

/** The details of one account. */
export function UserDetailsShape() {
  return (
    <LoadingFrame className="space-y-4 rounded-lg border p-4">
      <TextShape className="w-48" />
      <FieldsShape rows={1} />
      <RowsShape rows={2} second trail />
    </LoadingFrame>
  );
}
