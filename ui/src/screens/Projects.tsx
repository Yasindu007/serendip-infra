import { useState, type FormEvent } from "react";
import { apiFetch, apiList, ApiError, isShown, NetworkError } from "../api/client";
import type { Deployment, Environment, Project } from "../api/types";
import { ApiEquivalent } from "../components/ApiEquivalent";
import { TextField } from "../components/Field";
import { ProjectCards } from "../components/ProjectCards";
import { FormFailure, RequestError } from "../components/RequestError";
import { PageHeader } from "../components/Shell";
import { EmptyState, LoadingState } from "../components/States";
import { usePermissions } from "../hooks/usePermissions";
import { usePoll } from "../hooks/usePoll";
import { action } from "../lib/permissions";
import { Link, navigate } from "../lib/router";
import { dnsLabelError } from "./common";

// Projects and their Environments (bug #401). A Project's Ready says its
// pipeline is in place on the platform; an Environment has no reconciler
// and no status, so none is shown for it (constitution 6).
// A Project is the
// subscription (ADR 0019), and an Environment the resource group a
// Component is deployed into; its pipeline is the order releases move
// through them. Before this, only the CLI and API could make either.

export const projectPath = (id: string) => `/projects/${encodeURIComponent(id)}`;

export function ProjectList() {
  const projects = usePoll((s) => apiList<Project>("/v1/projects", s), 15_000, "projects");
  const envs = usePoll((s) => apiList<Environment>("/v1/environments", s), 30_000, "projects-envs");
  const deployments = usePoll((s) => apiList<Deployment>("/v1/deployments", s), 15_000, "projects-deployments");
  // A Project has no owner, so creating one is decided at "/".
  const create = usePermissions({}).can(action("Project", "write")) && (
    <Link className="button button--primary" to="/projects/new">
      New project
    </Link>
  );
  const none = projects.data?.length === 0 && !envs.data?.length;
  return (
    <>
      <PageHeader title="Projects" actions={none ? undefined : create} />
      {projects.data === undefined && projects.error ? (
        <RequestError error={projects.error} what="projects" />
      ) : projects.data === undefined || (envs.data === undefined && !envs.error) ? (
        <LoadingState what="projects" />
      ) : none ? (
        <EmptyState title="No projects yet" action={create || undefined}>
          A project holds apps and the environments they run in.
        </EmptyState>
      ) : (
        <ProjectCards projects={projects.data} envs={envs.data ?? []} deployments={deployments.data} />
      )}
    </>
  );
}

export function NewProject() {
  const [name, setName] = useState("");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<ApiError | NetworkError>();
  const nameError = touched ? dnsLabelError(name, "name") : undefined;
  const body = { metadata: { name }, spec: {} };

  async function submit(e: FormEvent) {
    e.preventDefault();
    setTouched(true);
    if (dnsLabelError(name, "name")) return;
    setBusy(true);
    setFailure(undefined);
    try {
      const created = await apiFetch<Project>("POST", "/v1/projects", body);
      navigate(projectPath(created.metadata.id));
    } catch (err) {
      if (isShown(err)) setFailure(err);
      setBusy(false);
    }
  }

  return (
    <>
      <PageHeader crumbs={[{ label: "Projects", to: "/projects" }]} title="Create project" />
      <form className="form" onSubmit={submit} noValidate>
        <TextField
          id="project-name"
          name="name"
          label="Name"
          hint="Lowercase letters, digits and hyphens, for example shop. Add its environments next."
          value={name}
          onChange={(e) => setName(e.target.value)}
          onBlur={() => setTouched(true)}
          {...(nameError ? { error: nameError } : {})}
          required
        />
        {failure && <FormFailure error={failure} />}
        <div className="form-actions">
          <button className="button button--primary" type="submit" disabled={busy}>
            {busy ? "Creating…" : "Create project"}
          </button>
          <Link className="button" to="/projects">
            Cancel
          </Link>
        </div>
        <ApiEquivalent request={{ method: "POST", path: "/v1/projects", body }} />
      </form>
    </>
  );
}
