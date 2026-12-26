import { useEffect, useRef, type ReactNode } from "react";
import { Link } from "../lib/router";
import { Icon } from "./Icon";

/** WithPanel lays a list and its side panel out: the list stays visible, except on a small screen. */
export function WithPanel({ panel, children }: { panel: ReactNode; children: ReactNode }) {
  return (
    <div className={panel ? "with-panel with-panel--open" : "with-panel"}>
      <div className="section">{children}</div>
      {panel}
    </div>
  );
}

/**
 * SidePanel is a quick look at one row of a list, with the previous and the
 * next in reach (spec 035 item 40). The item is in the address, so it can be
 * shared; fullPage opens the same thing as a page. Escape closes it, and
 * focus goes back to where it was.
 */
export function SidePanel({
  label,
  at,
  total,
  onMove,
  onClose,
  fullPage,
  children,
}: {
  label: string;
  /** Position in the list, from 0; -1 when the list shown doesn't hold it. */
  at: number;
  total: number;
  onMove: (to: number) => void;
  onClose: () => void;
  fullPage?: string;
  children: ReactNode;
}) {
  const ref = useRef<HTMLElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    const from = document.activeElement;
    ref.current?.focus({ preventScroll: true });
    const esc = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !document.querySelector("dialog[open]")) close.current();
    };
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("keydown", esc);
      if (from instanceof HTMLElement && from.isConnected) from.focus({ preventScroll: true });
    };
  }, []);
  return (
    <aside className="side-panel" aria-label={label} tabIndex={-1} ref={ref}>
      <div className="side-panel-head">
        {at >= 0 && (
          <span>
            {at + 1} of {total}
          </span>
        )}
        <span className="push" />
        <button type="button" className="icon-button" aria-label="Previous" disabled={at <= 0} onClick={() => onMove(at - 1)}>
          <Icon name="previous" size={18} />
        </button>
        <button type="button" className="icon-button" aria-label="Next" disabled={at < 0 || at >= total - 1} onClick={() => onMove(at + 1)}>
          <Icon name="next" size={18} />
        </button>
        {fullPage && (
          <Link to={fullPage} className="icon-button" aria-label="Open as a page">
            <Icon name="open" size={18} />
          </Link>
        )}
        <button type="button" className="icon-button" aria-label="Close" onClick={onClose}>
          <Icon name="close" size={18} />
        </button>
      </div>
      <div className="side-panel-body">{children}</div>
    </aside>
  );
}
