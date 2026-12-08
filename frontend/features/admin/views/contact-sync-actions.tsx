import { ChevronDown } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { formatTranslationTemplate, tx } from "../i18n/runtime";

export function ContactSyncActions({ name, children }: { name: string; children: ReactNode }) {
  const root = useRef<HTMLDetailsElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);

  function close(restoreFocus = false) {
    if (!root.current) return;
    root.current.open = false;
    if (restoreFocus) root.current.querySelector("summary")?.focus();
  }

  useEffect(() => {
    if (!open) return;
    function dismiss(event: PointerEvent) {
      if (event.target instanceof Node && !root.current?.contains(event.target)) close();
    }
    function reposition(event?: Event) {
      if (event?.target instanceof Node && panel.current?.contains(event.target)) return;
      const trigger = root.current?.querySelector("summary")?.getBoundingClientRect();
      const menu = panel.current;
      if (!trigger || !menu) return;
      const { width, height } = menu.getBoundingClientRect();
      menu.style.left = `${Math.max(8, Math.min(trigger.right - width, window.innerWidth - width - 8))}px`;
      menu.style.top = `${Math.max(8, Math.min(trigger.bottom + height + 8 > window.innerHeight ? trigger.top - height - 8 : trigger.bottom + 8, window.innerHeight - height - 8))}px`;
    }
    function resize() { close(root.current?.contains(document.activeElement)); }
    reposition();
    document.addEventListener("pointerdown", dismiss);
    window.addEventListener("scroll", reposition, true);
    window.addEventListener("resize", resize);
    return () => {
      document.removeEventListener("pointerdown", dismiss);
      window.removeEventListener("scroll", reposition, true);
      window.removeEventListener("resize", resize);
    };
  }, [open]);

  return <details className="contact-sync-more" ref={root} onToggle={event => setOpen(event.currentTarget.open)} onKeyDown={event => {
    if (event.key === "Escape") { event.preventDefault(); close(true); }
  }} onBlur={event => {
    if (event.relatedTarget instanceof Node && !event.currentTarget.contains(event.relatedTarget)) close();
  }}>
    <summary aria-label={formatTranslationTemplate(tx("更多操作：{name}"), { name })} className="button">{tx("更多操作")}<ChevronDown size={14} aria-hidden="true" /></summary>
    <div className="contact-sync-actions-menu" ref={panel} onClickCapture={event => {
      const button = event.target instanceof Element ? event.target.closest("button") : null;
      if (button && !button.disabled) close(true);
    }}>{children}</div>
  </details>;
}
