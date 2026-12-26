import { useEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, apiFetch, apiStream, isShown, type NetworkError } from "../api/client";
import type { Application, Component, Deployment, LogLine, RuntimeEvent, RuntimeObject } from "../api/types";
import { ApiEquivalent } from "../components/ApiEquivalent";
import { SelectField } from "../components/Field";
import { LogView } from "../components/LogView";
import { RequestError } from "../components/RequestError";
import { EmptyState, LoadingState, Notice } from "../components/States";
import { StatusText } from "../components/Status";
import { usePermissions } from "../hooks/usePermissions";
import { usePoll, useNow } from "../hooks/usePoll";
import { healthKind } from "../lib/health";
import { readLogs, readRuntime } from "../lib/permissions";
import { orderEnvironments, ownerOf } from "../lib/pipeline";
import { formatAge } from "../lib/time";
import { useDeployData } from "./app/data";

const enc = encodeURIComponent;

/**
 * RuntimeTab: what one of the Component's Deployments runs as on the
 * platform (spec 020): its objects and their health, recent events, and
 * logs, read live and followed on request.
 */
export function RuntimeTab({ app, comp, env }: { app: Application; comp: Component; env?: string | undefined }) {
  const projectId = ownerOf(app.metadata, "Project");
  const data = useDeployData(projectId, comp.metadata.id);
  const [chosen, setChosen] = useState<string>();

  if (data.error) return <RequestError error={data.error} what="deployments" />;
  if (projectId && !data.data) return <LoadingState what="deployments" />;
  const ordered = data.data ? orderEnvironments(data.data.project.spec.pipeline, data.data.envs) : [];
  const deployed = ordered.flatMap(({ env }) => {
    const d = data.data?.deployments.find((x) => ownerOf(x.metadata, "Environment") === env.metadata.id);
    return d ? [{ env: env.metadata.name, d }] : [];
  });
  if (deployed.length === 0) return <EmptyState title="Not deployed anywhere">Deploy it to see what it writes.</EmptyState>;
  const current = deployed.find((x) => x.d.metadata.id === chosen) ?? deployed.find((x) => ownerOf(x.d.metadata, "Environment") === env) ?? deployed[0]!;

  return (
    <>
      {deployed.length > 1 && (
        <SelectField
          id="runtime-env"
          label="Environment"
          value={current.d.metadata.id}
          onChange={(e) => setChosen(e.target.value)}
          options={deployed.map((x) => ({ value: x.d.metadata.id, label: x.env }))}
        />
      )}
      <DeploymentRuntime key={current.d.metadata.id} d={current.d} envName={current.env} />
    </>
  );
}

function DeploymentRuntime({ d, envName }: { d: Deployment; envName: string }) {
  const now = useNow();
  const id = d.metadata.id;
  const access = usePermissions({ kind: "Deployment", id });
  const canRead = access.can(readRuntime);
  const canLogs = access.can(readLogs);
  const objects = usePoll(
    (s) => (canRead ? apiFetch<{ objects: RuntimeObject[] }>("GET", `/v1/deployments/${enc(id)}/runtime`, undefined, s) : Promise.resolve(undefined)),
    10_000,
    `runtime-${id}-${canRead}`,
  );
  const events = usePoll(
    (s) => (canRead ? apiFetch<{ events: RuntimeEvent[] }>("GET", `/v1/deployments/${enc(id)}/events`, undefined, s) : Promise.resolve(undefined)),
    10_000,
    `events-${id}-${canRead}`,
  );

  return (
    <>
      <section className="section" aria-labelledby="rt-objects">
        <h2 id="rt-objects" className="section-title">
          Running in {envName}
        </h2>
        {canRead === false ? (
          <p className="state-body">Your roles here don't allow reading what this deployment runs as.</p>
        ) : objects.error ? (
          <RequestError error={objects.error} what="runtime objects" />
        ) : !objects.data ? (
          <LoadingState what="runtime objects" />
        ) : objects.data.objects.length === 0 ? (
          <p className="state-body">The platform reports nothing running for this deployment yet.</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th scope="col">Kind</th>
                  <th scope="col">Name</th>
                  <th scope="col">Health</th>
                  <th scope="col">Message</th>
                </tr>
              </thead>
              <tbody>
                {objects.data.objects.map((o) => (
                  <tr key={`${o.kind}/${o.name}`}>
                    <td>{o.kind}</td>
                    <td className="mono" translate="no">
                      {o.name}
                    </td>
                    <td>
                      <StatusText kind={healthKind(o.health)}>{o.health || "Unknown"}</StatusText>
                    </td>
                    <td>{o.message ?? ""}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <ApiEquivalent request={{ method: "GET", path: `/v1/deployments/${id}/runtime` }} />
      </section>

      <Logs
        idPrefix="rt"
        path={`/v1/deployments/${enc(id)}/logs`}
        allowed={canLogs}
        intro="The newest 100 lines from each instance."
        endWords={endWords}
      />

      <section className="section" aria-labelledby="rt-events">
        <h2 id="rt-events" className="section-title">
          Events
        </h2>
        {canRead === false ? null : events.error ? (
          <RequestError error={events.error} what="events" />
        ) : !events.data ? (
          <LoadingState what="events" />
        ) : (
          <EventsTable events={events.data.events} now={now} />
        )}
      </section>
    </>
  );
}

/** Events, newest first, with the rest on request. */
export function EventsTable({ events, now }: { events: RuntimeEvent[]; now: Date }) {
  const [allEvents, setAllEvents] = useState(false);
  if (events.length === 0) return <p className="state-body">No recent events.</p>;
  return (
    <>
      <div className="table-wrap">
        <table className="table">
          <thead>
            <tr>
              <th scope="col">When</th>
              <th scope="col">Type</th>
              <th scope="col">Reason</th>
              <th scope="col">Object</th>
              <th scope="col">Message</th>
            </tr>
          </thead>
          <tbody>
            {(allEvents ? events : events.slice(0, EVENTS_SHOWN)).map((e, i) => (
              <tr key={i}>
                <td>
                  <time dateTime={e.time} title={e.time}>
                    {formatAge(e.time, now)}
                  </time>
                  {(e.count ?? 0) > 1 && ` (${e.count} times)`}
                </td>
                <td>{e.type === "Warning" ? <StatusText kind="warn">Warning</StatusText> : e.type}</td>
                <td className="mono">{e.reason}</td>
                <td className="mono" translate="no">{`${e.objectKind} ${e.objectName}`}</td>
                <td>{e.message}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {events.length > EVENTS_SHOWN && (
        <div>
          <button type="button" className="button" onClick={() => setAllEvents(!allEvents)}>
            {allEvents ? `Show the newest ${EVENTS_SHOWN}` : `Show all ${events.length} events`}
          </button>
        </div>
      )}
    </>
  );
}

/** Events shown before "Show all": the newest, which is what explains the state now. */
const EVENTS_SHOWN = 10;

/** At most this many lines are kept on screen while following. */
const MAX_LINES = 5_000;

const endWords: Record<string, string> = {
  idle: "The stream stopped after 5 minutes without a new line.",
  ended: "The instances stopped writing.",
  error: "The platform failed part-way through, so some lines may be missing.",
};

/**
 * Logs: recent lines, and followed live with reconnect (spec 020), for a
 * Deployment or a build. path is the logs route without its query.
 * explain turns an error the reader should see in words (an expired
 * build) into text; anything else is shown as a request error.
 */
export function Logs({
  idPrefix,
  path: base,
  allowed,
  intro,
  endWords,
  canFollow = true,
  explain,
  reloadKey,
}: {
  idPrefix: string;
  path: string;
  allowed: boolean | undefined;
  intro: string;
  endWords: Record<string, string>;
  canFollow?: boolean;
  explain?: (err: ApiError | NetworkError) => ReactNode | undefined;
  /** When it changes (a build's phase), the recent lines are read again, unless they're being followed. */
  reloadKey?: string | undefined;
}) {
  const [lines, setLines] = useState<LogLine[]>();
  const [truncated, setTruncated] = useState(false);
  const [error, setError] = useState<ApiError | NetworkError>();
  const [following, setFollowing] = useState(false);
  const [ended, setEnded] = useState<string>();
  const stream = useRef<AbortController | undefined>(undefined);
  // The recent-lines read in flight, cancelled when following starts so a
  // late answer can't replace the streamed lines.
  const recent = useRef<AbortController | undefined>(undefined);
  // Counts follows started, so a recent read that began before the latest
  // one knows it's stale.
  const follows = useRef(0);
  const recentPath = `${base}?tailLines=100`;
  const followPath = `${base}?follow=true&tailLines=100`;

  async function loadRecent() {
    recent.current?.abort();
    const ctrl = new AbortController();
    recent.current = ctrl;
    const gen = follows.current;
    setError(undefined);
    try {
      const r = await apiFetch<{ lines: LogLine[]; truncated: boolean }>("GET", recentPath, undefined, ctrl.signal);
      // A recent read never replaces streamed lines: not one that began
      // before the latest follow (even if its answer beat the abort), nor
      // one that answers while a follow runs.
      if (ctrl.signal.aborted || gen !== follows.current || stream.current) return;
      setLines(r.lines ?? []);
      setTruncated(r.truncated);
    } catch (err) {
      if (isShown(err)) setError(err);
    }
  }

  useEffect(() => {
    if (!allowed) return;
    // The first run can come after a quick click on Follow: the stream's
    // lines win.
    if (!stream.current) void loadRecent();
    return () => {
      recent.current?.abort();
      stream.current?.abort();
      // So the next path's read isn't taken for a running follow.
      stream.current = undefined;
      setFollowing(false);
    };
  }, [base, allowed]);

  // A build that moved on has new lines (spec 022 T014 U1). Lines a
  // follow showed, even one that has ended, already include them and can
  // be more than a recent read's, so they're left alone.
  const firstKey = useRef(reloadKey);
  const followed = useRef(false);
  useEffect(() => {
    if (!allowed || reloadKey === firstKey.current) return;
    firstKey.current = reloadKey;
    if (!followed.current) void loadRecent();
  }, [reloadKey]);

  async function follow() {
    followed.current = true;
    follows.current++;
    recent.current?.abort();
    stream.current?.abort();
    const ctrl = new AbortController();
    stream.current = ctrl;
    setFollowing(true);
    setEnded(undefined);
    setError(undefined);
    setTruncated(false);
    setLines([]);
    // The server ends a stream after 10 minutes; reconnecting is the
    // console's job. A reconnect asks only for lines since the last one
    // seen, and drops what it already shows.
    let last: LogLine | undefined;
    // Set on a reconnect: lines before the last one seen were shown already.
    let resumeAt: LogLine | undefined;
    let path = followPath;
    try {
      for (;;) {
        const end = await apiStream<LogLine>(
          path,
          (l) => {
            if (resumeAt) {
              const r = resumeAt;
              if (Date.parse(l.time) < Date.parse(r.time) || (l.time === r.time && l.instance === r.instance && l.line === r.line)) return;
            }
            last = l;
            setLines((prev) => {
              const next = [...(prev ?? []), l];
              return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next;
            });
          },
          ctrl.signal,
        );
        if (end !== "maxDuration") {
          setEnded(end === undefined ? "The connection closed, so some lines may be missing." : (endWords[end] ?? `The stream ended (${end}).`));
          break;
        }
        resumeAt = last;
        const since = last ? Math.max(1, Math.ceil((Date.now() - Date.parse(last.time)) / 1000) + 1) : 1;
        path = `${base}?follow=true&sinceSeconds=${since}`;
      }
    } catch (err) {
      if (!ctrl.signal.aborted && isShown(err)) setError(err);
    } finally {
      if (stream.current === ctrl) {
        stream.current = undefined;
        setFollowing(false);
      }
    }
  }

  function stop() {
    stream.current?.abort();
    stream.current = undefined;
    setFollowing(false);
    setEnded("You stopped following.");
  }

  const explained = error && explain?.(error);
  return (
    <section className="section" aria-labelledby={`${idPrefix}-logs`}>
      <h2 id={`${idPrefix}-logs`} className="section-title">
        Logs
      </h2>
      {allowed === false ? (
        <p className="state-body">Logs can hold sensitive data, so reading them needs its own permission (the Log Reader role), which your roles here don't include.</p>
      ) : allowed === undefined ? (
        <LoadingState what="your access" />
      ) : (
        <>
          <div className="form-actions">
            {following ? (
              <button type="button" className="button" onClick={stop}>
                Stop following
              </button>
            ) : (
              <>
                {canFollow && (
                  <button type="button" className="button button--primary" onClick={() => void follow()}>
                    Follow
                  </button>
                )}
                <button type="button" className="button" onClick={() => void loadRecent()}>
                  Refresh
                </button>
              </>
            )}
          </div>
          <p className="field-hint" role="status">
            {following ? "Following: new lines appear as they're written." : (ended ?? intro)}
          </p>
          {explained ? <p className="state-body">{explained}</p> : error ? <RequestError error={error} what="logs" /> : !lines ? <LoadingState what="logs" /> : <LogView lines={lines} label="Log lines" following={following} />}
          {truncated && <Notice>Only the newest lines are shown.</Notice>}
          <ApiEquivalent request={{ method: "GET", path: following ? followPath : recentPath }} />
        </>
      )}
    </section>
  );
}
