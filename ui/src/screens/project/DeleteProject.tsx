import { useState } from "react";
import type { Project } from "../../api/types";
import { DeleteConfirm } from "../../components/Delete";
import type { MenuItem } from "../../components/Menu";
import { usePermissions } from "../../hooks/usePermissions";
import { action } from "../../lib/permissions";
import { navigate } from "../../lib/router";

/** Deleting a Project, from its Overview's More menu and its Settings: the same dialog and the same reason why not. */
export function useProjectDelete(project: Project | undefined) {
  const [asking, setAsking] = useState(false);
  const allowed = usePermissions(project ? { kind: "Project", id: project.metadata.id } : {}).can(action("Project", "delete"));
  const reason = allowed === false ? "Your roles here don't allow deleting this project." : undefined;
  const ask = () => setAsking(true);
  const items: MenuItem[] = project ? [{ label: "Delete project", danger: true, onSelect: ask, reason }] : [];
  const dialog = project && asking && (
    <DeleteConfirm
      target={{ kind: "Project", id: project.metadata.id, name: project.metadata.name }}
      cascade
      onDeleted={(approval) => navigate(approval ? `/approvals/${encodeURIComponent(approval)}` : "/projects")}
      onCancel={() => setAsking(false)}
    />
  );
  return { items, dialog, ask, allowed };
}
