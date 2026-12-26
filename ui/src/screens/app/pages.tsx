import { apiFetch } from "../../api/client";
import type { Application, Component } from "../../api/types";
import { RequestError } from "../../components/RequestError";
import { PageHeader } from "../../components/Shell";
import { LoadingState } from "../../components/States";
import { Tabs } from "../../components/Tabs";
import { usePoll } from "../../hooks/usePoll";
import { ownerOf } from "../../lib/pipeline";
import { Link } from "../../lib/router";
import { ObservabilityTab } from "../Observability";
import { RuntimeTab } from "../Runtime";
import { AppBuilds } from "./Builds";
import { AppConfiguration, AppSecrets, AppVolumes } from "./Configuration";
import { appPath } from "./data";
import { AppDeployments } from "./Deployments";
import { AppOverview } from "./Overview";

const enc = encodeURIComponent;

export type Section = "" | "deployments" | "builds" | "configuration" | "secrets" | "volumes" | "logs" | "metrics";

/** An app's pages: they share the app itself, and each shows one thing. */
export function AppPage({ appId, id, section = "", env, item, page, deployment }: { appId: string; id: string; section?: Section; env?: string | undefined; item?: string | undefined; page?: string; deployment?: string }) {
  const comp = usePoll((s) => apiFetch<Component>("GET", `/v1/components/${enc(id)}`, undefined, s), 5_000, `comp-${id}`);
  const app = usePoll((s) => apiFetch<Application>("GET", `/v1/applications/${enc(appId)}`, undefined, s), 30_000, `comp-app-${appId}`);
  const error = comp.error ?? app.error;
  if (error) return <RequestError error={error} what="app" action={<Link to="/projects">All projects</Link>} />;
  if (!comp.data || !app.data) return <LoadingState what="the app" />;
  const c = comp.data;
  const a = app.data;
  const project = ownerOf(a.metadata, "Project");
  const common = { project, appId, comp: c };
  // Without a Project it can't run anywhere, so there's no more to it than this.
  const tabs = !project && (
    <Tabs
      label="App sections"
      base={appPath(undefined, appId, id)}
      current={section === "" || section === "builds" || section === "configuration" ? section || "overview" : "overview"}
      tabs={[
        { id: "overview", label: "Overview" },
        { id: "builds", label: "Builds" },
        { id: "configuration", label: "Configuration", to: appPath(undefined, appId, id, "edit") },
      ]}
    />
  );
  const shown = () => {
    if (section === "builds") return <AppBuilds {...common} item={item} page={page} />;
    if (section === "configuration") return <AppConfiguration {...common} deployment={deployment} />;
    if (project && section === "deployments") return <AppDeployments project={project} app={a} comp={c} />;
    if (project && section === "secrets") return <AppSecrets comp={c} />;
    if (project && section === "volumes") return <AppVolumes comp={c} />;
    if (project && section === "logs")
      return (
        <>
          <PageHeader title="Logs" />
          <RuntimeTab app={a} comp={c} env={env} />
        </>
      );
    if (project && section === "metrics")
      return (
        <>
          <PageHeader title="Metrics" />
          <ObservabilityTab app={a} comp={c} />
        </>
      );
    return <AppOverview project={project} app={a} comp={c} env={env} updatedAt={comp.updatedAt} />;
  };
  return (
    <>
      {tabs}
      {shown()}
    </>
  );
}
