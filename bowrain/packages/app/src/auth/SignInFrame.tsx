import type { ReactNode } from "react";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  PageContainer,
  Skeleton,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";

const Product = () => (
  <p className="mb-6 text-center text-sm font-medium text-muted-foreground">Bowrain</p>
);

/** One step of the sign-in: its title, and the form or the buttons under it. */
export function SignInFrame({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children?: ReactNode;
}) {
  return (
    <PageContainer width="narrow" className="py-16">
      <Product />
      <Card>
        <CardHeader>
          <CardTitle>
            <h1>{title}</h1>
          </CardTitle>
          {description && <CardDescription>{description}</CardDescription>}
        </CardHeader>
        {children && <CardContent className="space-y-4">{children}</CardContent>}
      </Card>
    </PageContainer>
  );
}

/** The sign-in while the browser waits for its first step, or for the page after it. */
export function SignInLoading() {
  return (
    <PageContainer width="narrow" className="py-16" role="status" aria-label={t("Loading")}>
      <Product />
      <Skeleton className="h-64 w-full rounded-xl" />
    </PageContainer>
  );
}
