// Which page an address opens (spec 035 plan decision 1). The frame, Home
// and a Project's overview are in the first load; every other area loads on
// demand, and early when a link to it is pointed at (decision 5).
import { useEffect, type ReactNode } from "react";
import { placeOf } from "./lib/addresses";
import { area } from "./lib/lazy";
import { modern, withQuery } from "./lib/oldAddresses";
import { parseScopeParam } from "./lib/permissions";
import { match, navigate, onPrefetch } from "./lib/router";
import { NotFound } from "./screens/common";
import { InProject } from "./screens/InProject";
import { findAccess, findApplication, findOwner, Moved } from "./screens/Moved";
import { Home } from "./screens/Home";
import { PageHeader } from "./components/Shell";
import { NewProject, ProjectList } from "./screens/Projects";
import { ProjectOverviewPage } from "./screens/project/Overview";

const access = area(() => import("./screens/AccessPage"));
const AccessPage = access.page((m) => m.AccessPage);
const ai = area(() => import("./screens/AISettings"));
const AISettingsPage = ai.page((m) => m.AISettingsPage);
const projectSettings = area(() => import("./screens/project/Settings"));
const ProjectSettings = projectSettings.page((m) => m.ProjectSettings);
const insights = area(() => import("./screens/Insights"));
const ProjectInsights = insights.page((m) => m.ProjectInsights);
const alerts = area(() => import("./screens/Alerts"));
const AlertsPage = alerts.page((m) => m.AlertsPage);
const AlertDetail = alerts.page((m) => m.AlertDetail);
const apps = area(() => import("./screens/Applications"));
const ApplicationDetail = apps.page((m) => m.ApplicationDetail);
const ApplicationList = apps.page((m) => m.ApplicationList);
const NewApplication = apps.page((m) => m.NewApplication);
const approvals = area(() => import("./screens/Approvals"));
const ApprovalList = approvals.page((m) => m.ApprovalList);
const ApprovalDetail = approvals.page((m) => m.ApprovalDetail);
const comps = area(() => import("./screens/app/pages"));
const AppPage = comps.page((m) => m.AppPage);
const appForm = area(() => import("./screens/app/Form"));
const AppForm = appForm.page((m) => m.AppForm);
const costs = area(() => import("./screens/Costs"));
const CostsPage = costs.page((m) => m.CostsPage);
const ProjectCosts = costs.page((m) => m.ProjectCosts);
const https = area(() => import("./screens/HTTPSSettings"));
const HTTPSSettingsPage = https.page((m) => m.HTTPSSettingsPage);
const incidents = area(() => import("./screens/Incidents"));
const IncidentsPage = incidents.page((m) => m.IncidentsPage);
const IncidentDetail = incidents.page((m) => m.IncidentDetail);
const nodes = area(() => import("./screens/Nodes"));
const NodesPage = nodes.page((m) => m.NodesPage);
const NodeDetail = nodes.page((m) => m.NodeDetail);
const PlanDetail = nodes.page((m) => m.PlanDetail);
const notifications = area(() => import("./screens/Notifications"));
const NotificationsPage = notifications.page((m) => m.NotificationsPage);
const platform = area(() => import("./screens/Platform"));
const PackagesPage = platform.page((m) => m.PackagesPage);
const PlatformPage = platform.page((m) => m.PlatformPage);
const backup = area(() => import("./screens/PlatformBackup"));
const PlatformBackupPage = backup.page((m) => m.PlatformBackupPage);
const PlatformBackupDetail = backup.page((m) => m.PlatformBackupDetail);
const PlatformRestorePage = backup.page((m) => m.PlatformRestorePage);
const secrets = area(() => import("./screens/Secrets"));
const SecretList = secrets.page((m) => m.SecretList);
const SecretDetail = secrets.page((m) => m.SecretDetail);
const secretsSettings = area(() => import("./screens/SecretsSettings"));
const SecretsSettingsPage = secretsSettings.page((m) => m.SecretsSettingsPage);
const finish = area(() => import("./screens/SetupFinish"));
const SetupFinishPage = finish.page((m) => m.SetupFinishPage);
const storage = area(() => import("./screens/Storage"));
const VolumesPage = storage.page((m) => m.VolumesPage);
const VolumeDetail = storage.page((m) => m.VolumeDetail);
const BackupDetail = storage.page((m) => m.BackupDetail);
const vaults = area(() => import("./screens/BackupVaults"));
const NewVault = vaults.page((m) => m.NewVault);
const VaultDetail = vaults.page((m) => m.VaultDetail);
const templates = area(() => import("./screens/Templates"));
const TemplateGallery = templates.page((m) => m.TemplateGallery);
const TemplateDetail = templates.page((m) => m.TemplateDetail);
const CreateFromTemplate = templates.page((m) => m.CreateFromTemplate);
const topology = area(() => import("./screens/Topology"));
const ApplicationTopology = topology.page((m) => m.ApplicationTopology);

type Params = Record<string, string>;
interface Route {
  at: string;
  area?: { prefetch: () => void };
  show: (p: Params, q: URLSearchParams) => ReactNode;
}

const app = "/projects/:p/applications/:a";
const comp = `${app}/components/:c`;

/** A link may fill in the add form (spec 036: a deployment's identity). */
function principalIn(q: URLSearchParams) {
  const id = q.get("principal");
  return q.get("principalType") === "workload" && id ? ({ type: "workload", id } as const) : undefined;
}

/** The pages of an Application and of its Components, at a base address: a Project's, or the old one for an Application without a Project. */
const applicationRoutes = (app: string): Route[] => [
  { at: app, area: apps, show: (p) => <ApplicationDetail id={p.a!} /> },
  { at: `${app}/topology`, area: topology, show: (p) => <ApplicationTopology id={p.a!} /> },
  { at: `${app}/components/new`, area: appForm, show: (p) => <AppForm project={p.p} appId={p.a!} /> },
  { at: `${app}/components/:c`, area: comps, show: (p, q) => <AppPage appId={p.a!} id={p.c!} env={q.get("env") ?? undefined} section={q.get("tab") === "builds" ? "builds" : ""} item={q.get("item") ?? undefined} /> },
  { at: `${app}/components/:c/deployments/:id/configure`, area: comps, show: (p) => <AppPage appId={p.a!} id={p.c!} section="configuration" deployment={p.id!} /> },
  { at: `${app}/components/:c/builds`, area: comps, show: (p, q) => <AppPage appId={p.a!} id={p.c!} section="builds" item={q.get("item") ?? undefined} /> },
  { at: `${app}/components/:c/builds/:b`, area: comps, show: (p) => <AppPage appId={p.a!} id={p.c!} section="builds" page={p.b!} /> },
];

const withoutProject: Route[] = [...applicationRoutes("/applications/:a"), { at: "/applications/:a/components/:c/edit", area: comps, show: (p) => <AppPage appId={p.a!} id={p.c!} section="configuration" /> }];

export const routes: Route[] = [
  { at: "/", show: () => <Home /> },
  { at: "/projects", show: () => <ProjectList /> },
  { at: "/projects/new", show: () => <NewProject /> },
  { at: "/projects/:p", show: (p, q) => <ProjectOverviewPage id={p.p!} env={q.get("env") ?? undefined} /> },
  { at: "/projects/:p/access", area: access, show: (p, q) => <AccessPage scope={q.get("env") ? { kind: "Environment", id: q.get("env")! } : { kind: "Project", id: p.p! }} initial={principalIn(q)} /> },
  { at: "/projects/:p/secrets", area: secrets, show: (p) => <SecretList ownerId={p.p!} /> },
  { at: "/projects/:p/settings", area: projectSettings, show: (p) => <ProjectSettings id={p.p!} /> },
  { at: "/projects/:p/applications/new", area: apps, show: (p) => <NewApplication project={p.p!} /> },
  {
    at: "/projects/:p/costs",
    area: costs,
    show: (p) => (
      <>
        <PageHeader title="Costs" />
        <ProjectCosts id={p.p!} />
      </>
    ),
  },
  {
    at: "/projects/:p/delivery",
    area: insights,
    show: (p) => (
      <>
        <PageHeader title="Delivery" />
        <ProjectInsights id={p.p!} />
      </>
    ),
  },
  ...applicationRoutes(app),
  { at: `${app}/access`, area: access, show: (p, q) => <AccessPage scope={{ kind: "Application", id: p.a! }} initial={principalIn(q)} /> },
  { at: `${app}/secrets`, area: secrets, show: (p) => <SecretList ownerId={p.a!} /> },
  { at: `${comp}/access`, area: access, show: (p, q) => <AccessPage scope={{ kind: "Component", id: p.c! }} initial={principalIn(q)} /> },
  ...(["deployments", "configuration", "secrets", "volumes", "logs", "metrics", "traces", "network", "alerts"] as const).map(
    (section): Route => ({ at: `${comp}/${section}`, area: comps, show: (p, q) => <AppPage appId={p.a!} id={p.c!} section={section} env={q.get("env") ?? undefined} item={q.get("item") ?? undefined} /> }),
  ),

  { at: "/applications", area: apps, show: () => <ApplicationList /> },
  { at: "/applications/new", area: apps, show: () => <NewApplication /> },
  { at: "/templates", area: templates, show: () => <TemplateGallery /> },
  { at: "/templates/:id", area: templates, show: (p) => <TemplateDetail id={p.id!} /> },
  { at: "/templates/:id/create", area: templates, show: (p) => <CreateFromTemplate id={p.id!} /> },
  {
    at: "/access",
    area: access,
    show: (_p, q) => {
      const scope = parseScopeParam(q.get("scope"));
      if (!scope) return <NotFound />;
      const page = <AccessPage scope={scope} initial={principalIn(q)} />;
      const moves = scope.kind && scope.id && ["Application", "Component", "Environment"].includes(scope.kind);
      return moves ? (
        <Moved from={`/access?${q}`} find={findAccess(scope.kind!, scope.id!, q)}>
          {page}
        </Moved>
      ) : (
        page
      );
    },
  },
  {
    at: "/secrets",
    area: secrets,
    show: (_p, q) => {
      const owner = q.get("owner");
      return owner ? (
        <Moved from={`/secrets?${q}`} find={findOwner(owner)}>
          <SecretList ownerId={owner} />
        </Moved>
      ) : (
        <SecretList />
      );
    },
  },
  { at: "/secrets/:id", area: secrets, show: (p) => <SecretDetail id={p.id!} /> },
  { at: "/volumes", area: storage, show: (_p, q) => <VolumesPage tab={q.get("tab") ?? "volumes"} /> },
  { at: "/volumes/vaults/new", area: vaults, show: () => <NewVault /> },
  { at: "/volumes/vaults/:id", area: vaults, show: (p) => <VaultDetail id={p.id!} /> },
  { at: "/volumes/backups/:id", area: storage, show: (p) => <BackupDetail id={p.id!} /> },
  { at: "/volumes/:id", area: storage, show: (p) => <VolumeDetail id={p.id!} /> },
  { at: "/costs", area: costs, show: (_p, q) => <CostsPage tab={q.get("tab") ?? "overview"} /> },
  { at: "/setup/finish", area: finish, show: () => <SetupFinishPage /> },
  { at: "/platform", area: platform, show: () => <PlatformPage /> },
  { at: "/packages", area: platform, show: () => <PackagesPage /> },
  { at: "/backup", area: backup, show: () => <PlatformBackupPage /> },
  { at: "/backup/restore", area: backup, show: () => <PlatformRestorePage /> },
  { at: "/backup/:id", area: backup, show: (p) => <PlatformBackupDetail id={p.id!} /> },
  { at: "/nodes", area: nodes, show: () => <NodesPage /> },
  { at: "/nodes/plans/:id", area: nodes, show: (p) => <PlanDetail id={p.id!} /> },
  { at: "/nodes/:id", area: nodes, show: (p) => <NodeDetail id={p.id!} /> },
  { at: "/approvals", area: approvals, show: () => <ApprovalList /> },
  { at: "/approvals/:id", area: approvals, show: (p) => <ApprovalDetail id={p.id!} /> },
  { at: "/alerts", area: alerts, show: (_p, q) => <AlertsPage query={q} /> },
  { at: "/alerts/:id", area: alerts, show: (p) => <AlertDetail id={p.id!} /> },
  { at: "/incidents", area: incidents, show: (_p, q) => <IncidentsPage query={q} /> },
  { at: "/incidents/:id", area: incidents, show: (p) => <IncidentDetail id={p.id!} /> },
  { at: "/settings/notifications", area: notifications, show: () => <NotificationsPage /> },
  { at: "/settings/ai", area: ai, show: () => <AISettingsPage /> },
  { at: "/settings/secrets", area: secretsSettings, show: () => <SecretsSettingsPage /> },
  { at: "/settings/domain", area: https, show: () => <HTTPSSettingsPage /> },
];

/** The first route that matches, written before a more general one. */
export function find(list: Route[], path: string): { route: Route; params: Params } | undefined {
  for (const route of list) {
    const params = match(route.at, path);
    if (params) return { route, params };
  }
  return undefined;
}

onPrefetch((path) => (find(routes, path) ?? find(withoutProject, path))?.route.area?.prefetch());

/** Whether an address has a page: the menus show only what does. */
export const opens = (to: string) => find(routes, to.split(/[?#]/, 1)[0]!) !== undefined;

export function Routes({ path, query }: { path: string; query: URLSearchParams }) {
  const here = withQuery(path, query);
  const now = modern(here, path);
  useEffect(() => {
    if (now !== here) navigate(now, { replace: true });
  }, [now, here]);
  if (now !== here) return null;

  const found = find(routes, path);
  if (found) {
    const page = found.route.show(found.params, query);
    const place = placeOf(path);
    return place ? (
      <InProject key={`${place.project}/${place.application ?? ""}/${place.component ?? ""}`} place={place} env={query.get("env") ?? undefined}>
        {page}
      </InProject>
    ) : (
      page
    );
  }
  const old = find(withoutProject, path);
  if (!old) return <NotFound />;
  return (
    <Moved key={here} from={here} find={findApplication(old.params.a!, path, query)}>
      {old.route.show(old.params, query)}
    </Moved>
  );
}
