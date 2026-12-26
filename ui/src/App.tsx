import { Suspense, useEffect, useState, useSyncExternalStore } from "react";
import { apiFetch, apiList, apiPage, isShown, onSessionEnded, signOut, type ApiError, type NetworkError } from "./api/client";
import type { AlertSummary, Approval, NodeResource, RestoreReview, SessionInfo } from "./api/types";
import { connectionLost, onConnection } from "./api/connection";
import type { CertificatesView } from "./api/https";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { RequestError } from "./components/RequestError";
import { Shell } from "./components/Shell";
import { Banner, LoadingState } from "./components/States";
import { usePoll } from "./hooks/usePoll";
import { Link, useLocation } from "./lib/router";
import { platformRestorePath, resumedEvent } from "./lib/platformbackup";
import { certificateTrouble, troubleSentence } from "./lib/certificateBanner";
import { isMember } from "./lib/nodes";
import { isSingleNode, topologySentence } from "./lib/topology";
import { Routes } from "./routes";
import { SignIn } from "./screens/SignIn";
import { lazyNamed } from "./lib/lazy";
import type { SetupStateView } from "./api/setup";
import { wizardState } from "./lib/setupState";

// Spec 033: the wizard runs once per install, so it's never in the first load.
const SetupWizard = lazyNamed(() => import("./screens/Setup").then((m) => m.SetupWizard));

type SessionState = { kind: "checking" } | { kind: "signedIn"; info: SessionInfo } | { kind: "signedOut"; ended: boolean } | { kind: "error"; error: ApiError | NetworkError };

export function App() {
  const { path, query } = useLocation();
  const [session, setSession] = useState<SessionState>({ kind: "checking" });
  // GET /v1/setup answers without sign-in (spec 033): while the install
  // isn't set up, installing or restoring, the wizard is all there is. A
  // server without the route (404) or that can't answer counts as set up:
  // the session check then says what's wrong.
  const [setup, setSetup] = useState<SetupStateView | null>();

  useEffect(() => {
    const ctrl = new AbortController();
    apiFetch<SetupStateView>("GET", "/v1/setup", undefined, ctrl.signal)
      .then(setSetup)
      .catch((err) => {
        if (isShown(err)) setSetup(null);
      });
    return () => ctrl.abort();
  }, []);

  useEffect(() => {
    const ctrl = new AbortController();
    apiFetch<SessionInfo>("GET", "/v1/session", undefined, ctrl.signal)
      .then((info) => setSession({ kind: "signedIn", info }))
      .catch((err) => {
        if (!isShown(err)) return;
        if ("status" in err && err.status === 401) setSession({ kind: "signedOut", ended: false });
        else setSession({ kind: "error", error: err });
      });
    return () => ctrl.abort();
  }, []);

  // Any request that learns the session is over sends the person to sign in,
  // keeping where they were.
  useEffect(() => onSessionEnded(() => setSession((s) => (s.kind === "signedIn" ? { kind: "signedOut", ended: true } : s))), []);

  const returnTo = path === "/signin" ? "/" : path + (query.toString() ? `?${query}` : "");

  if (setup === undefined) return <LoadingState what="Serendip" />;
  if (setup && wizardState(setup.state)) {
    return (
      <ErrorBoundary at="setup">
        <Suspense fallback={<LoadingState what="the setup" />}>
          <SetupWizard initial={setup} />
        </Suspense>
      </ErrorBoundary>
    );
  }

  if (path === "/signin" || session.kind === "signedOut") {
    return <SignIn returnTo={path === "/signin" ? (query.get("return") ?? "/") : returnTo} error={path === "/signin" ? query.get("error") : null} ended={session.kind === "signedOut" && session.ended} />;
  }
  if (session.kind === "checking") return <LoadingState what="your session" />;
  if (session.kind === "error") {
    return (
      <main className="signin" id="main">
        <RequestError error={session.error} what="your session" />
      </main>
    );
  }

  async function handleSignOut() {
    const next = await signOut().catch(() => "/");
    // The provider's end-session page, or the console's own root.
    const safe = next.startsWith("/") && !next.startsWith("//") ? next : /^https?:\/\//.test(next) ? next : "/";
    window.location.assign(safe);
  }

  return (
    <SignedIn path={path} actor={session.info.actor} onSignOut={handleSignOut} unfinished={setup?.state === "installed"}>
      <ErrorBoundary at={path}>
        <Suspense fallback={<LoadingState what="the page" />}>
          <Routes path={path} query={query} />
        </Suspense>
      </ErrorBoundary>
    </SignedIn>
  );
}

function SignedIn({ path, actor, onSignOut, unfinished, children }: { path: string; actor: string; onSignOut: () => void; unfinished: boolean; children: React.ReactNode }) {
  const nodes = usePoll((s) => apiList<NodeResource>("/v1/nodes", s), 60_000, "topology");
  const members = Array.isArray(nodes.data) ? nodes.data.filter(isMember).length : undefined;
  // Paused after a restore (spec 038): said on every page until someone
  // resumes. Anyone who can't read the review gets nothing here, and the
  // server's 409 says why on their first change.
  const restore = usePoll((s) => apiFetch<RestoreReview>("GET", "/v1/platform/restore", undefined, s).catch(() => null), 60_000, "paused");
  const paused = restore.data?.paused === true ? restore.data : undefined;
  const refreshRestore = restore.refresh;
  useEffect(() => {
    window.addEventListener(resumedEvent, refreshRestore);
    return () => window.removeEventListener(resumedEvent, refreshRestore);
  }, [refreshRestore]);
  // A served certificate in trouble (spec 034): said on every page while
  // it lasts. Anyone who can't read the certificates gets nothing here.
  const certs = usePoll((s) => apiFetch<CertificatesView>("GET", "/v1/platform/certificates", undefined, s).catch(() => null), 60_000, "certificates");
  const trouble = certificateTrouble(certs.data);
  const lost = useSyncExternalStore(onConnection, connectionLost);
  const banner = (
    <>
      {lost && <Banner tone="danger">Can't reach Serendip. This is the last known data; trying again.</Banner>}
      {trouble && path !== "/settings/domain" && (
        <Banner tone={trouble.worst === "expiring" ? "warn" : "danger"}>
          {troubleSentence(trouble)} <Link to="/settings/domain">Domain and certificates</Link>
        </Banner>
      )}
      {unfinished && path !== "/setup/finish" && (
        <Banner>
          Serendip is installed, and setup isn't finished: the currency and Serendip's own backup are left. <Link to="/setup/finish">Finish setting up</Link>
        </Banner>
      )}
      {paused && (
        <Banner>
          Serendip was restored from a backup taken {new Date(paused.restore.backupAt).toLocaleString()} and is paused: it answers reads and changes nothing until an Owner of the platform reviews the
          restore and resumes. <Link to={platformRestorePath}>Review the restore</Link>
        </Banner>
      )}
      {members !== undefined && isSingleNode(members) && <Banner>{topologySentence(members)}</Banner>}
    </>
  );
  // Pending approvals the person can see, for the rail. A full page (100)
  // reads "100+" rather than a count it doesn't have.
  const pending = usePoll((s) => apiPage<Approval>("/v1/approvals?phase=Pending&limit=100", s), 30_000, "rail-pending");
  const waiting = pending.data ? (pending.data.next ? "100+" : String(pending.data.items.length)) : undefined;
  // The bell's firing counts, by severity (spec 024).
  const alerts = usePoll((s) => apiFetch<AlertSummary>("GET", "/v1/alerts/summary", undefined, s), 30_000, "bell");
  return (
    <Shell path={path} actor={actor} onSignOut={onSignOut} banner={banner} waiting={waiting === "0" ? undefined : waiting} alerts={alerts.data}>
      {children}
    </Shell>
  );
}
