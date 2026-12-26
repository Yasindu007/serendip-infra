// A minimal history router (ADR 0012: no routing library). Routes are
// matched by the app from the current path; links are real <a href>s, so
// middle-click and Ctrl/Cmd-click open new tabs as usual.
import { useSyncExternalStore, type AnchorHTMLAttributes, type MouseEvent } from "react";
import { decode, keepEnvironment } from "./addresses";
import { modern } from "./oldAddresses";

const listeners = new Set<() => void>();

function subscribe(fn: () => void) {
  listeners.add(fn);
  window.addEventListener("popstate", fn);
  return () => {
    listeners.delete(fn);
    window.removeEventListener("popstate", fn);
  };
}

function snapshot() {
  return window.location.pathname + window.location.search;
}

/** The current path plus query, re-rendering on navigation. */
export function useLocation(): { path: string; query: URLSearchParams } {
  const loc = useSyncExternalStore(subscribe, snapshot);
  const [path, search = ""] = loc.split("?", 2) as [string, string?];
  return { path, query: new URLSearchParams(search) };
}

/** The address a link really leads to: today's, with the environment kept inside a Project. */
export function href(to: string): string {
  const here = { path: window.location.pathname, query: new URLSearchParams(window.location.search) };
  return keepEnvironment(modern(to, here.path), here);
}

/** Navigates within the console. Only same-origin paths are accepted. */
export function navigate(to: string, { replace = false } = {}) {
  if (!to.startsWith("/") || to.startsWith("//")) return;
  to = href(to);
  const from = window.location.pathname;
  if (replace) window.history.replaceState(null, "", to);
  else window.history.pushState(null, "", to);
  listeners.forEach((fn) => fn());
  // A new page starts at its top; the same page, looked at differently, stays put.
  const main = document.getElementById("main");
  if (main && window.location.pathname !== from) main.scrollTop = 0;
}

type LinkProps = Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & { to: string };

let prefetch: (path: string) => void = () => undefined;
/** Says how to load a page's code early; the route table does (routes.tsx). */
export const onPrefetch = (fn: typeof prefetch) => void (prefetch = fn);

/** Link loads its page's code as soon as it's pointed at or focused, so opening it is instant. */
export function Link({ to, onClick, onPointerEnter, onFocus, ...rest }: LinkProps) {
  const target = href(to);
  const early = () => prefetch(target.split(/[?#]/, 1)[0]!);
  function handle(e: MouseEvent<HTMLAnchorElement>) {
    onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    navigate(to);
  }
  return (
    <a
      href={target}
      onClick={handle}
      onPointerEnter={(e) => {
        onPointerEnter?.(e);
        early();
      }}
      onFocus={(e) => {
        onFocus?.(e);
        early();
      }}
      {...rest}
    />
  );
}

/** Matches "/applications/:id" style patterns; returns params or null. */
export function match(pattern: string, path: string): Record<string, string> | null {
  const p = pattern.split("/").filter(Boolean);
  const s = path.split("/").filter(Boolean);
  if (p.length !== s.length) return null;
  const params: Record<string, string> = {};
  for (let i = 0; i < p.length; i++) {
    const seg = p[i]!;
    const val = s[i]!;
    if (seg.startsWith(":")) params[seg.slice(1)] = decode(val);
    else if (seg !== val) return null;
  }
  return params;
}
