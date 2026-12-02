"use client";

import * as React from "react";
import { toast } from "sonner";
import { ApprovalRecords } from "@/components/approval-records";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Task } from "@/lib/types";

export function InterceptTab({ taskId, task, onUpdated }: { taskId: string; task: Task | null; onUpdated: () => void }) {
  const [saving, setSaving] = React.useState(false);
  const [trusted, setTrusted] = React.useState(task?.unrestricted_egress ?? false);
  React.useEffect(() => setTrusted(task?.unrestricted_egress ?? false), [taskId, task?.unrestricted_egress]);
  const updateTrust = async (enabled: boolean) => {
    setSaving(true);
    try {
      const updated = await api.updateTask(taskId, { unrestricted_egress: enabled });
      setTrusted(updated.unrestricted_egress ?? false);
      onUpdated();
      toast.success(t("Saved"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t("Save failed"));
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle>{t("Task network access")}</CardTitle>
          <CardDescription>{t("Changes apply to new connections. Approval never resumes or replays a script; run a new minimal test after approval.")}</CardDescription>
        </CardHeader>
        <CardContent className="flex items-start justify-between gap-4">
          <div className="space-y-1">
            <label htmlFor="task-unrestricted-egress" className="font-medium">{t("Trusted task: allow all outbound destinations")}</label>
            <p className="text-muted-foreground text-sm">{t("Only this task bypasses target approval and domain/IP/CIDR allow and block rules, including restrictions on private addresses. Other tasks keep their own settings.")}</p>
            <p className="text-sm">{trusted ? t("Current policy: all outbound destinations allowed") : t("Current policy: task scope and network controls apply")}</p>
          </div>
          <Switch id="task-unrestricted-egress" checked={trusted} disabled={saving || !task} onCheckedChange={updateTrust} />
        </CardContent>
      </Card>
      <ApprovalRecords key={taskId} taskId={taskId} />
    </div>
  );
}
