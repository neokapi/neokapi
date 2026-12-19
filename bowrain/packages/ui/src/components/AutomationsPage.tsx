import { Badge, Button, Card, SectionHeading, Switch } from "@neokapi/ui-primitives";
import { useState, useCallback, useMemo } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { useApi } from "../context/ApiContext";
import type { AutomationRule, AutomationCondition, AutomationAction } from "../types/api";
import { AutomationRuleEditor } from "./AutomationRuleEditor";
import { AutomationHistory } from "./AutomationHistory";
import { t } from "@neokapi/i18n-react/runtime";

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

interface AutomationsPageProps {
  workspaceSlug: string;
  projectId: string;
}

export function AutomationsPage({ workspaceSlug, projectId }: AutomationsPageProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const rulesQueryKey = ["automations", "rules", workspaceSlug, projectId];

  const {
    data: rules,
    isLoading,
    error,
  } = useQuery({
    queryKey: rulesQueryKey,
    queryFn: () => api.listAutomationRules(workspaceSlug, projectId),
    staleTime: 15_000,
  });

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingRule, setEditingRule] = useState<AutomationRule | undefined>();

  const createMutation = useMutation({
    mutationFn: (data: {
      name: string;
      trigger: string;
      conditions: AutomationCondition[];
      actions: AutomationAction[];
      enabled: boolean;
    }) => api.createAutomationRule(workspaceSlug, projectId, data),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: rulesQueryKey });
      setEditorOpen(false);
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({
      ruleId,
      data,
    }: {
      ruleId: string;
      data: {
        name: string;
        trigger: string;
        conditions: AutomationCondition[];
        actions: AutomationAction[];
        enabled: boolean;
      };
    }) => api.updateAutomationRule(workspaceSlug, projectId, ruleId, data),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: rulesQueryKey });
      setEditorOpen(false);
      setEditingRule(undefined);
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (ruleId: string) => api.deleteAutomationRule(workspaceSlug, projectId, ruleId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: rulesQueryKey });
    },
  });

  const toggleMutation = useMutation({
    mutationFn: ({ ruleId, enabled }: { ruleId: string; enabled: boolean }) =>
      api.toggleAutomationRule(workspaceSlug, projectId, ruleId, enabled),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: rulesQueryKey });
    },
  });

  const handleNewRule = useCallback(() => {
    setEditingRule(undefined);
    setEditorOpen(true);
  }, []);

  const handleEditRule = useCallback((rule: AutomationRule) => {
    setEditingRule(rule);
    setEditorOpen(true);
  }, []);

  const handleSave = useCallback(
    (data: {
      name: string;
      trigger: string;
      conditions: AutomationCondition[];
      actions: AutomationAction[];
      enabled: boolean;
    }) => {
      if (editingRule) {
        updateMutation.mutate({ ruleId: editingRule.id, data });
      } else {
        createMutation.mutate(data);
      }
    },
    [editingRule, createMutation, updateMutation],
  );

  const handleDelete = useCallback(
    (ruleId: string) => {
      if (window.confirm("Delete this automation rule?")) {
        deleteMutation.mutate(ruleId);
      }
    },
    [deleteMutation],
  );

  const ruleNames = useMemo(() => {
    const map: Record<string, string> = {};
    for (const r of rules ?? []) {
      map[r.id] = r.name;
    }
    return map;
  }, [rules]);

  return (
    <div className="space-y-6 max-w-[720px]">
      {/* Active Rules */}
      <Card className="p-6">
        <div className="flex items-center justify-between mb-4">
          <div>
            <SectionHeading count={rules?.length}>Automation Rules</SectionHeading>
            <p className="mt-1 text-[13px] text-muted-foreground">
              Automate actions when events occur in this project
            </p>
          </div>
          <Button size="sm" onClick={handleNewRule}>
            New Rule
          </Button>
        </div>

        {isLoading && (
          <div className="py-8 text-center text-sm text-muted-foreground">Loading rules...</div>
        )}

        {error && (
          <div className="py-8 text-center text-sm text-destructive">
            Failed to load rules: {(error as Error).message}
          </div>
        )}

        {rules && rules.length === 0 && (
          <div className="py-8 text-center text-sm text-muted-foreground">
            No automation rules yet. Create one to get started.
          </div>
        )}

        {rules && rules.length > 0 && (
          <div className="space-y-2">
            {rules.map((rule) => (
              <div key={rule.id} className="flex items-center gap-4 rounded-md border px-4 py-3">
                <Switch
                  checked={rule.enabled}
                  onCheckedChange={(enabled) => toggleMutation.mutate({ ruleId: rule.id, enabled })}
                  disabled={toggleMutation.isPending}
                />
                <div className="flex-1 min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-medium truncate">{rule.name}</span>
                    {rule.builtin && <Badge variant="secondary">built-in</Badge>}
                  </div>
                  <div className="text-xs text-muted-foreground mt-0.5">
                    Trigger: {rule.trigger}
                    {rule.actions.length > 0 && (
                      <span className="ml-2">
                        &middot;{" "}
                        {t("{count, plural, one {# action} other {# actions}}", {
                          count: rule.actions.length,
                        })}
                      </span>
                    )}
                  </div>
                </div>
                <div className="flex items-center gap-1">
                  <Button variant="ghost" size="sm" onClick={() => handleEditRule(rule)}>
                    Edit
                  </Button>
                  {!rule.builtin && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => handleDelete(rule.id)}
                      disabled={deleteMutation.isPending}
                      className="text-destructive hover:text-destructive"
                    >
                      Delete
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* Execution History */}
      <Card className="p-6">
        <div className="mb-4">
          <SectionHeading>Execution History</SectionHeading>
          <p className="mt-1 text-[13px] text-muted-foreground">Recent automation executions</p>
        </div>
        <AutomationHistory
          workspaceSlug={workspaceSlug}
          projectId={projectId}
          ruleNames={ruleNames}
        />
      </Card>

      {/* Rule editor dialog */}
      <AutomationRuleEditor
        open={editorOpen}
        onOpenChange={(open) => {
          setEditorOpen(open);
          if (!open) setEditingRule(undefined);
        }}
        workspaceSlug={workspaceSlug}
        projectId={projectId}
        rule={editingRule}
        onSave={handleSave}
        saving={createMutation.isPending || updateMutation.isPending}
      />
    </div>
  );
}
