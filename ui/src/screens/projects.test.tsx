import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "../App";

// Creating Projects (bug #401). Their own pages are in project/project.test.tsx.

const json = (status: number, body: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

let calls: Array<{ url: string; init: RequestInit }>;

function mockFetch(routes: Record<string, unknown>, handler: (url: string, init: RequestInit) => Response | undefined = () => undefined) {
  calls = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      const handled = handler(url, init);
      if (handled) return handled;
      if (url in routes && (init.method ?? "GET") === "GET") return json(200, routes[url]);
      return json(200, []);
    }),
  );
}

const goTo = (path: string) => window.history.replaceState(null, "", path);
const perms = (scope: string) => `/v1/authorization/permissions?scope=${encodeURIComponent(scope)}`;
const owner = { scope: "/", permissions: [{ actions: ["*"] }] };
const reader = { scope: "/", permissions: [{ actions: ["*/read"] }] };
const meta = (id: string, name: string, kind: string, ownerRefs?: Array<{ kind: string; id: string }>) => ({
  id,
  name,
  kind,
  ...(ownerRefs ? { ownerRefs } : {}),
  createdAt: "2026-11-29T00:00:00Z",
  updatedAt: "2026-11-29T00:00:00Z",
  resourceVersion: 3,
});
const session = { actor: "person:pat", method: "session" };
const project = { metadata: meta("p1", "shop", "Project"), spec: {}, status: {} };

beforeEach(() => {
  goTo("/");
  vi.stubGlobal("scrollTo", () => {});
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("projects", () => {
  it("creates a project and opens it", async () => {
    goTo("/projects");
    const p9 = { ...project, metadata: meta("p9", "shop", "Project") };
    mockFetch({ "/v1/session": session, [perms("/")]: owner, "/v1/projects": [], "/v1/projects/p9": p9 }, (url, init) =>
      url === "/v1/projects" && init.method === "POST" ? json(201, p9) : undefined,
    );
    render(<App />);
    expect(await screen.findByText("No projects yet")).toBeTruthy();
    fireEvent.click(await screen.findByRole("link", { name: "New project" }));

    const name = await screen.findByLabelText(/^Name/);
    fireEvent.change(name, { target: { value: "Bad Name" } });
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    expect(calls.some((c) => c.init.method === "POST")).toBe(false); // refused before sending

    fireEvent.change(name, { target: { value: "shop" } });
    expect(screen.getByText(/POST \/v1\/projects/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() => expect(window.location.pathname).toBe("/projects/p9"));
    const post = calls.find((c) => c.init.method === "POST")!;
    expect(JSON.parse(String(post.init.body))).toEqual({ metadata: { name: "shop" }, spec: {} });
  });

  it("hides creating from a reader", async () => {
    goTo("/projects");
    mockFetch({ "/v1/session": session, [perms("/")]: reader, "/v1/projects": [project] });
    render(<App />);
    expect(await screen.findByRole("link", { name: /^shop/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "New project" })).toBeNull();
  });

  it("points a new application at projects when there are none", async () => {
    goTo("/applications/new");
    mockFetch({ "/v1/session": session, [perms("/")]: owner, "/v1/projects": [] });
    render(<App />);
    expect(await screen.findByRole("link", { name: "Create a project" })).toBeTruthy();
  });
});
