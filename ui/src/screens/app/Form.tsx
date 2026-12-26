import { useEffect, useRef, useState, type FormEvent } from "react";
import { apiFetch, apiList, isShown, type ApiError, type NetworkError } from "../../api/client";
import type { Application, Component, Secret } from "../../api/types";
import { ApiEquivalent, type ApiRequest } from "../../components/ApiEquivalent";
import { SelectField, TextField } from "../../components/Field";
import { Icon } from "../../components/Icon";
import { FormFailure, RequestError } from "../../components/RequestError";
import { PageHeader } from "../../components/Shell";
import { Expand, say } from "../../components/Small";
import { LoadingState, Notice } from "../../components/States";
import { useOptional } from "../../hooks/useOptional";
import { usePoll } from "../../hooks/usePoll";
import { applicationPath } from "../../lib/addresses";
import { emptySource, fromSpec, isSSH, takenBySpec, toSpec, validate, type ComponentFormState, type FormErrors, type SourceFields } from "../../lib/componentForm";
import { availability } from "../../lib/health";
import { ownerOf } from "../../lib/pipeline";
import { Link, navigate } from "../../lib/router";
import { defaultSecretFilesPath } from "../../lib/secretFiles";
import { putSpec } from "../../lib/specWrite";
import { SecretEnvEditor } from "../SecretEnv";
import { SecretFilesEditor } from "../SecretFiles";
import { VolumesEditor } from "../VolumeFields";
import { appPath } from "./data";

let rowKey = 1000;
const nextKey = () => rowKey++;

/** What waits under "Advanced": it opens by itself when it holds something, or something wrong. */
const isAdvanced = (key: string) => /^(path|dockerfile|secretFiles|volume)/.test(key);

/**
 * AppForm makes an app, or changes its configuration for every environment:
 * its image or source, ports and variables, and the rest under "Advanced".
 */
export function AppForm({ project, appId, id }: { project: string | undefined; appId: string; id?: string }) {
  const creating = id === undefined;
  const [state, setState] = useState<ComponentFormState>({ name: "", from: "image", image: "", source: emptySource, ports: [{ key: nextKey(), name: "http", port: "80", expose: true }], env: [], secretEnv: [], secretFiles: [], secretFilesPath: "", volumes: [] });
  const [existing, setExisting] = useState<Component>();
  const [loadError, setLoadError] = useState<ApiError | NetworkError>();
  const [submitted, setSubmitted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<ApiError | NetworkError>();
  const [advanced, setAdvanced] = useState(false);
  const errorSummary = useRef<HTMLDivElement>(null);
  const app = usePoll((s) => apiFetch<Application>("GET", `/v1/applications/${encodeURIComponent(appId)}`, undefined, s), 60_000, `form-app-${appId}`);

  useEffect(() => {
    if (creating) return;
    const ctrl = new AbortController();
    apiFetch<Component>("GET", `/v1/components/${encodeURIComponent(id)}`, undefined, ctrl.signal)
      .then((c) => {
        setExisting(c);
        setState(fromSpec(c.metadata.name, c.spec));
        const s = c.spec;
        setAdvanced(Boolean(s.volumes?.length || s.secretFiles?.files?.length || s.source?.path || s.source?.dockerfile));
      })
      .catch((err) => isShown(err) && setLoadError(err));
    return () => ctrl.abort();
  }, [creating, id]);

  // Dependencies have no field here (they're set through the API): kept as stored.
  const dependencies = existing?.spec.dependencies;
  const dependencyEnvs = (dependencies ?? []).map((d) => d.env);
  const errors: FormErrors = submitted ? validate(state, { creating, dependencyEnvs }) : {};
  const spec = { ...toSpec(state), ...(dependencies && dependencies.length > 0 ? { dependencies } : {}) };
  const request: ApiRequest = creating
    ? { method: "POST", path: "/v1/components", body: { metadata: { name: state.name.trim(), ownerRefs: [{ kind: "Application", id: appId }] }, spec } }
    : { method: "PUT", path: `/v1/components/${id}`, body: existing ? { ...existing, spec } : undefined };

  if (loadError) return <RequestError error={loadError} what="app" />;
  if (!creating && !existing) return <LoadingState what="the configuration" />;

  function update(patch: Partial<ComponentFormState>) {
    setState((s) => ({ ...s, ...patch }));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setSubmitted(true);
    const wrong = Object.keys(validate(state, { creating, dependencyEnvs }));
    if (wrong.length > 0) {
      if (wrong.some(isAdvanced)) setAdvanced(true);
      requestAnimationFrame(() => errorSummary.current?.focus());
      return;
    }
    setBusy(true);
    setFailure(undefined);
    try {
      // An edit retries past a status-only change (lib/specWrite).
      const saved = existing && !creating ? await putSpec(request.path, existing, spec) : await apiFetch<Component>("POST", request.path, request.body);
      say(creating ? "App created" : "Saved");
      navigate(appPath(project, appId, saved.metadata.id));
    } catch (err) {
      if (isShown(err)) setFailure(err);
      setBusy(false);
    }
  }

  const errorCount = Object.keys(errors).length;
  return (
    <>
      {creating && <PageHeader title="New app" meta={app.data && `In ${app.data.metadata.name}`} />}
      <form className="form" onSubmit={submit} noValidate>
        {errorCount > 0 && (
          <div ref={errorSummary} tabIndex={-1}>
            <Notice tone="danger">
              {errorCount === 1 ? "One field needs attention." : `${errorCount} fields need attention.`} Nothing was sent.
            </Notice>
          </div>
        )}

        {creating && (
          <TextField
            id="comp-name"
            label="Name"
            hint="Lowercase letters, digits and hyphens, for example web."
            value={state.name}
            onChange={(e) => update({ name: e.target.value })}
            {...(errors.name ? { error: errors.name } : {})}
            required
          />
        )}
        <fieldset>
          <legend>Image</legend>
          <div className="rows">
            <label className="checkbox">
              <input type="radio" name="comp-from" checked={state.from === "image"} onChange={() => update({ from: "image" })} />
              A ready-made image
            </label>
            <label className="checkbox">
              <input type="radio" name="comp-from" checked={state.from === "source"} onChange={() => update({ from: "source" })} />
              Built from source in Git
            </label>
            {state.from === "image" ? (
              <TextField
                id="comp-image"
                label="Image"
                hint="For example nginx:1.27."
                mono
                value={state.image}
                onChange={(e) => update({ image: e.target.value })}
                {...(errors.image ? { error: errors.image } : {})}
                required
              />
            ) : (
              <SourceForm source={state.source} errors={errors} unchanged={!creating && sameSource(existing, state.source)} onChange={(patch) => update({ source: { ...state.source, ...patch } })} />
            )}
          </div>
        </fieldset>

        <fieldset>
          <legend>Ports</legend>
          <div className="rows">
            {state.ports.length === 0 && <p className="field-hint">No ports, so nothing can connect to it.</p>}
            {state.ports.map((p, i) => (
              <div className="row" key={p.key}>
                <TextField
                  id={`port-${p.key}-name`}
                  label="Port name"
                  value={p.name}
                  onChange={(e) => update({ ports: state.ports.map((x) => (x.key === p.key ? { ...x, name: e.target.value } : x)) })}
                  {...(errors[`port-${i}-name`] ? { error: errors[`port-${i}-name`] } : {})}
                />
                <TextField
                  id={`port-${p.key}-port`}
                  label="Port"
                  inputMode="numeric"
                  value={p.port}
                  onChange={(e) => update({ ports: state.ports.map((x) => (x.key === p.key ? { ...x, port: e.target.value } : x)) })}
                  {...(errors[`port-${i}-port`] ? { error: errors[`port-${i}-port`] } : {})}
                />
                <label className="checkbox">
                  <input type="checkbox" checked={p.expose} onChange={(e) => update({ ports: state.ports.map((x) => (x.key === p.key ? { ...x, expose: e.target.checked } : x)) })} />
                  Open to the internet or your network
                </label>
                <button type="button" className="button" aria-label={`Remove port ${p.name || i + 1} from this form`} onClick={() => update({ ports: state.ports.filter((x) => x.key !== p.key) })}>
                  Remove
                </button>
              </div>
            ))}
            <div>
              <button type="button" className="button" onClick={() => update({ ports: [...state.ports, { key: nextKey(), name: "", port: "", expose: false }] })}>
                <Icon name="plus" /> Add port
              </button>
            </div>
          </div>
        </fieldset>

        <fieldset>
          <legend>Environment variables</legend>
          <p className="field-hint">Shown in plain text. Put passwords under secret variables.</p>
          <div className="rows">
            {state.env.map((v, i) => (
              <div className="row" key={v.key}>
                <TextField
                  id={`env-${v.key}-name`}
                  label="Name"
                  mono
                  value={v.name}
                  onChange={(e) => update({ env: state.env.map((x) => (x.key === v.key ? { ...x, name: e.target.value } : x)) })}
                  {...(errors[`env-${i}-name`] ? { error: errors[`env-${i}-name`] } : {})}
                />
                <TextField id={`env-${v.key}-value`} label="Value" mono value={v.value} onChange={(e) => update({ env: state.env.map((x) => (x.key === v.key ? { ...x, value: e.target.value } : x)) })} />
                <button type="button" className="button" aria-label={`Remove variable ${v.name || i + 1} from this form`} onClick={() => update({ env: state.env.filter((x) => x.key !== v.key) })}>
                  Remove
                </button>
              </div>
            ))}
            <div>
              <button type="button" className="button" onClick={() => update({ env: [...state.env, { key: nextKey(), name: "", value: "" }] })}>
                <Icon name="plus" /> Add variable
              </button>
            </div>
          </div>
        </fieldset>

        <SecretEnvEditor
          idPrefix="comp-senv"
          legend="Secret variables"
          hint="Each takes one key of a Secret. The value is never shown."
          rows={state.secretEnv}
          onChange={(secretEnv) => update({ secretEnv })}
          taken={takenBySpec(state, dependencyEnvs)}
          projectId={app.data ? ownerOf(app.data.metadata, "Project") : undefined}
          listErrors={Object.fromEntries(Object.entries(errors).flatMap(([k, v]) => (k.startsWith("secretEnv-") && v ? [[k.slice(10), v]] : [])))}
        />

        <Expand title="Advanced" open={advanced}>
          {state.from === "source" && <SourcePathFields source={state.source} errors={errors} onChange={(patch) => update({ source: { ...state.source, ...patch } })} />}
          <SecretFilesEditor
            idPrefix="comp-sfile"
            legend="Secret files"
            hint="Each puts one key of a Secret in a file. The app's identity needs the Secrets User role on it."
            rows={state.secretFiles}
            onChange={(secretFiles) => update({ secretFiles })}
            mountPath={state.secretFilesPath}
            onMountPath={(secretFilesPath) => update({ secretFilesPath })}
            mountHint={`Where the files go. Empty means ${defaultSecretFilesPath}.`}
            mountError={errors["secretFiles-path"]}
            projectId={app.data ? ownerOf(app.data.metadata, "Project") : undefined}
          />

          <VolumesEditor
            rows={state.volumes}
            onChange={(volumes) => update({ volumes })}
            errors={Object.fromEntries(Object.entries(errors).flatMap(([k, v]) => (k.startsWith("volume-") && v ? [[k.slice(7), v]] : [])))}
          />
          {errors["volume-ports"] && <p className="field-error">{errors["volume-ports"]}</p>}
        </Expand>

        {failure && <FormFailure error={failure} />}
        <div className="form-actions">
          <button className="button button--primary" type="submit" disabled={busy}>
            {busy ? (creating ? "Creating…" : "Saving…") : creating ? "Create app" : "Save changes"}
          </button>
          <Link className="button" to={creating ? (project ? applicationPath(project, appId) : `/applications/${encodeURIComponent(appId)}`) : appPath(project, appId, id)}>
            Cancel
          </Link>
        </div>
        <ApiEquivalent request={request} />
      </form>
    </>
  );
}

/** Whether the form's source is the one stored: the server doesn't recheck it then. */
function sameSource(c: Component | undefined, f: SourceFields): boolean {
  const s = c?.spec.source;
  if (!s) return false;
  return (
    s.repository === f.repository.trim() &&
    (s.branch ?? "") === f.branch.trim() &&
    (s.path ?? "") === f.path.trim() &&
    (s.dockerfile ?? "") === f.dockerfile.trim() &&
    (s.credentialSecret ?? "") === f.credentialSecret &&
    Boolean(s.autoBuild) === f.autoBuild
  );
}

/**
 * SourceForm: the Git repository a Component is built from (spec 022), a
 * credential Secret for a private one, and auto-build. A new or changed
 * source needs the builds package ready; the server refuses it otherwise,
 * so the form says so first.
 */
function SourceForm({ source, errors, unchanged, onChange }: { source: SourceFields; errors: FormErrors; unchanged: boolean; onChange: (patch: Partial<SourceFields>) => void }) {
  const opt = useOptional("build");
  const state = availability(opt.readiness);
  const secrets = usePoll((s) => apiList<Secret>("/v1/secrets", s), 60_000, "source-secrets");
  const known = secrets.data ?? [];
  // A Secret named already but not listed (not readable, or deleted) stays
  // selectable, so saving the form doesn't silently drop it.
  const options = [
    { value: "", label: "None: a public repository" },
    ...known.map((x) => ({ value: x.metadata.id, label: x.metadata.name })),
    ...(source.credentialSecret && !known.some((x) => x.metadata.id === source.credentialSecret) ? [{ value: source.credentialSecret, label: `Secret ${source.credentialSecret}` }] : []),
  ];
  return (
    <>
      {opt.loaded && state !== "ready" && !unchanged && (
        <Notice>
          Building needs the {opt.packageName} package, which {state === "installing" ? "is still installing" : state === "notReady" ? "isn't ready" : "isn't installed"}. <Link to="/packages">See packages</Link>
        </Notice>
      )}
      <TextField
        id="src-repository"
        label="Repository"
        hint="For example https://github.com/org/app.git."
        mono
        value={source.repository}
        onChange={(e) => onChange({ repository: e.target.value })}
        {...(errors.repository ? { error: errors.repository } : {})}
        required
      />
      <TextField id="src-branch" label="Branch (optional)" hint="Defaults to main." mono value={source.branch} onChange={(e) => onChange({ branch: e.target.value })} {...(errors.branch ? { error: errors.branch } : {})} />
      <SelectField
        id="src-credential"
        label="Credential"
        hint="For a private repository: a Secret with its user name and password or token. You need permission to read its value."
        value={source.credentialSecret}
        onChange={(e) => onChange({ credentialSecret: e.target.value })}
        options={options}
      />
      {secrets.error && <p className="field-hint">The list of Secrets couldn't be read.</p>}
      <label className="checkbox">
        <input type="checkbox" checked={source.autoBuild} onChange={(e) => onChange({ autoBuild: e.target.checked })} />
        Build each new commit
      </label>
      <p className="field-hint">
        {source.autoBuild && isSSH(source.repository)
          ? "New commits can't be seen on an SSH URL. Use the https:// one, or start builds yourself."
          : "Checked every 5 minutes. No webhook needed."}
      </p>
    </>
  );
}

/** Where in the repository to build: seldom needed. */
function SourcePathFields({ source, errors, onChange }: { source: SourceFields; errors: FormErrors; onChange: (patch: Partial<SourceFields>) => void }) {
  return (
    <>
      <TextField
        id="src-path"
        label="Path (optional)"
        hint="The folder to build, inside the repository. Defaults to its root."
        mono
        value={source.path}
        onChange={(e) => onChange({ path: e.target.value })}
        {...(errors.path ? { error: errors.path } : {})}
      />
      <TextField
        id="src-dockerfile"
        label="Dockerfile (optional)"
        hint="Relative to the path. Defaults to Dockerfile."
        mono
        value={source.dockerfile}
        onChange={(e) => onChange({ dockerfile: e.target.value })}
        {...(errors.dockerfile ? { error: errors.dockerfile } : {})}
      />
    </>
  );
}
