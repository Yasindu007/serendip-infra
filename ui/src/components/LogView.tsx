import { useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import type { LogLine } from "../api/types";

/** A line's height before it's been measured, and how far beyond the view lines are drawn. */
const LINE = 20;
const BEYOND = 160;
/** What's drawn where the box can't be measured (tests). */
const UNMEASURED = 480;

// A line is the same object for as long as it's shown, so it carries its own
// key: dropping the oldest lines never re-draws the ones that stay.
const ids = new WeakMap<LogLine, number>();
let nextId = 0;
function idOf(l: LogLine): number {
  let id = ids.get(l);
  if (id === undefined) ids.set(l, (id = nextId++));
  return id;
}

/**
 * LogView shows workload log lines as plain text: never HTML, never
 * interpreted (a line can hold anything the workload printed). Only the
 * lines in view are in the page (spec 035 item 45, P4), so 5,000 cost what
 * 40 do. With the newest line last it starts there, and stays there as
 * lines arrive, unless the person has scrolled up to read.
 */
export function LogView({ lines, label, following = false, newestLast = false }: { lines: LogLine[]; label: string; following?: boolean; newestLast?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const above = useRef<HTMLDivElement>(null);
  const below = useRef<HTMLDivElement>(null);
  const heights = useRef(new WeakMap<LogLine, number>());
  const [pinned, setPinned] = useState(newestLast);
  const [top, setTop] = useState(0);
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  // The line at the top of the view, and how far into it: what stays put
  // when lines above it are measured or dropped.
  const anchor = useRef<{ line: LogLine; into: number } | undefined>(undefined);
  /** Where the box was last put, to tell a person's scroll from lines growing under it. */
  const put = useRef(0);

  const name = useMemo(() => shortNames(lines), [lines]);

  const height = box.current?.clientHeight || UNMEASURED;
  const starts = new Float64Array(lines.length + 1);
  for (let i = 0; i < lines.length; i++) starts[i + 1] = starts[i]! + (heights.current.get(lines[i]!) ?? LINE);
  const total = starts[lines.length]!;
  // Pinned to the end, the view is the end, wherever the box still is.
  const from = pinned ? Math.max(0, total - height) : Math.min(top, Math.max(0, total - height));
  const first = lineAt(starts, from - BEYOND);
  const last = Math.min(lines.length, lineAt(starts, from + height + BEYOND) + 1);

  useLayoutEffect(() => {
    const el = box.current;
    if (!el || !above.current || !below.current) return;
    let changed = false;
    const rows = el.querySelectorAll<HTMLElement>(".log-line");
    rows.forEach((row, i) => {
      const line = lines[first + i];
      const h = row.getBoundingClientRect().height;
      if (!line || h <= 0 || Math.abs((heights.current.get(line) ?? LINE) - h) < 0.5) return;
      heights.current.set(line, h);
      changed = true;
    });
    if (changed) return redraw();
    above.current.style.height = `${starts[first]}px`;
    below.current.style.height = `${total - starts[last]!}px`;
    if (pinned) {
      el.scrollTop = el.scrollHeight;
      put.current = el.scrollTop;
    } else if (anchor.current) {
      const at = lines.indexOf(anchor.current.line);
      const want = at < 0 ? 0 : starts[at]! + anchor.current.into;
      if (Math.abs(el.scrollTop - want) > 1) el.scrollTop = want;
    }
  });

  // A new width wraps lines differently, so they're measured again.
  useEffect(() => {
    const el = box.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let width = el.clientWidth;
    const ro = new ResizeObserver(() => {
      if (el.clientWidth === width) return;
      width = el.clientWidth;
      heights.current = new WeakMap();
      redraw();
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [lines.length === 0]);

  // The next lines are a new read, which starts where any does.
  if (lines.length === 0 && pinned !== newestLast) setPinned(newestLast);
  if (lines.length === 0) return <p className="state-body">No log lines in this range.</p>;
  return (
    <div
      ref={box}
      className="log"
      role="log"
      // Lines drawn by scrolling aren't news.
      aria-live={following && pinned ? "polite" : "off"}
      aria-label={label}
      tabIndex={0}
      translate="no"
      onScroll={(e) => {
        const el = e.currentTarget;
        const at = lineAt(starts, el.scrollTop);
        anchor.current = lines[at] && { line: lines[at], into: el.scrollTop - starts[at]! };
        if (newestLast && el.scrollHeight - el.scrollTop - el.clientHeight < 24) setPinned(true);
        else if (el.scrollTop < put.current - 2) setPinned(false);
        setTop(el.scrollTop);
      }}
    >
      <div ref={above} />
      {lines.slice(first, last).map((l) => (
        <div key={idOf(l)} className="log-line">
          <time dateTime={l.time} title={l.time} className="log-meta">
            {logTime(l.time)}
          </time>
          {name(l.instance) && (
            <span className="log-meta" title={l.instance}>
              {name(l.instance)}
            </span>
          )}
          <span className="log-text">{l.line}</span>
        </div>
      ))}
      <div ref={below} />
    </div>
  );
}

/**
 * What tells the instances apart: nothing for a single one, else their names
 * without the parts they all start with ("5bxtp", not "web-57f8497999-5bxtp").
 * Lines of several apps name the app first ("web web-57f8-5bxtp"): that
 * stays, and only an app with several instances says which.
 */
export function shortNames(lines: LogLine[]): (instance: string) => string {
  const split = (instance: string): [string, string[]] => {
    const at = instance.lastIndexOf(" ");
    return [instance.slice(0, at + 1), instance.slice(at + 1).split("-")];
  };
  const groups = new Map<string, Set<string>>();
  for (const l of lines) {
    const [app] = split(l.instance);
    groups.set(app, (groups.get(app) ?? new Set()).add(l.instance));
  }
  const same = new Map<string, number>();
  for (const [app, names] of groups) {
    const all = [...names].map((n) => split(n)[1]);
    let n = 0;
    if (all.length > 1) while (all.every((p) => p.length > n + 1 && p[n] === all[0]![n])) n++;
    same.set(app, all.length > 1 ? n : Infinity);
  }
  return (instance) => {
    const [app, name] = split(instance);
    return (app + name.slice(same.get(app)).join("-")).trim();
  };
}

/** The line that covers y: the last one starting at or before it. */
export function lineAt(starts: Float64Array, y: number): number {
  let lo = 0;
  let hi = Math.max(0, starts.length - 2);
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (starts[mid]! <= y) lo = mid;
    else hi = mid - 1;
  }
  return lo;
}

/**
 * logTime is a line's time of day in the viewer's time zone, to the
 * millisecond, as the charts beside it use local time (spec 023 T013:
 * UTC here beside a local-time chart read 5½ hours apart). The full UTC
 * timestamp is the element's title.
 */
export function logTime(t: string | undefined): string {
  if (!t) return "";
  const d = new Date(t);
  if (Number.isNaN(d.getTime())) return t;
  return timeOfDay.format(d);
}
// One formatter: making one per line is what costs.
const timeOfDay = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", fractionalSecondDigits: 3 });
