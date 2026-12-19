import type { KeyboardEvent } from "react";

export function containDialogTab(event: KeyboardEvent<HTMLElement>) {
  if (event.key !== "Tab" || event.defaultPrevented) return;
  const root = event.currentTarget;
  if ((event.target as Element).closest('[role="dialog"]') !== root) return;
  const items = Array.from(root.querySelectorAll<HTMLElement>(
    'a[href],button:enabled,input:enabled,select:enabled,textarea:enabled,summary,[tabindex]'
  )).filter(el => el.tabIndex >= 0 && el.getClientRects().length && !el.closest("[inert]"));
  const first = items[0], last = items[items.length - 1];
  if (document.activeElement === (event.shiftKey ? first : last)) {
    event.preventDefault();
    (event.shiftKey ? last : first)?.focus();
  }
}
