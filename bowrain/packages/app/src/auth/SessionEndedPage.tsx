import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  PageContainer,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { signIn } from "../passage-link";

/** For a person whose session ended while they were at the identity provider. */
export function SessionEndedPage({ returnPath }: { returnPath?: string }) {
  return (
    <PageContainer width="narrow" className="py-16">
      <Card>
        <CardHeader>
          <CardTitle>{t("Your session has ended")}</CardTitle>
          <CardDescription>{t("Sign in again to go on.")}</CardDescription>
        </CardHeader>
        <CardContent>
          <Button className="w-full" onClick={() => signIn(returnPath ?? "/")}>
            {t("Sign in")}
          </Button>
        </CardContent>
      </Card>
    </PageContainer>
  );
}
