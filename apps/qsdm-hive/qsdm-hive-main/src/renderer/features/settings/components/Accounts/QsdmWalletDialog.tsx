import React, { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';

type PropsType = {
  title: string;
  onClose: () => void;
  /** While false, the close button, Escape and a click outside do nothing (for example, while recovery words are shown). */
  canClose?: boolean;
  children: React.ReactNode;
};

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ');

/** The controls in the window that Tab can reach, in order (hidden ones left out). */
const focusableIn = (root: HTMLElement) =>
  Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
    (element) =>
      element.getClientRects().length > 0 &&
      !element.closest('[aria-hidden="true"]')
  );

/**
 * A Settings > Wallet window over the page: rendered into document.body (so no parent can clip it), centred, and
 * never taller than the window; its own content scrolls when the window is very small. Tab and Shift+Tab stay
 * inside the window, and when it closes the focus goes back to the button that opened it.
 */
export function QsdmWalletDialog({
  title,
  onClose,
  canClose = true,
  children,
}: PropsType) {
  const panelRef = useRef<HTMLDivElement>(null);
  // The control that had the focus when the window opened (the button that opened it). Read during the first
  // render, before the window moves the focus to its first field.
  const openerRef = useRef<HTMLElement | null>(
    typeof document !== 'undefined' &&
      document.activeElement instanceof HTMLElement &&
      document.activeElement !== document.body
      ? document.activeElement
      : null
  );
  const titleId = `qsdm-wallet-dialog-${title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')}`;

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && canClose) {
        onClose();
        return;
      }
      if (event.key !== 'Tab') return;
      const panel = panelRef.current;
      if (!panel) return;
      const items = focusableIn(panel);
      if (items.length === 0) {
        event.preventDefault();
        panel.focus();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      const active = document.activeElement;
      const inside = active instanceof Node && panel.contains(active);
      if (event.shiftKey) {
        if (!inside || active === first || active === panel) {
          event.preventDefault();
          last.focus();
        }
      } else if (!inside || active === last) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [canClose, onClose]);

  useEffect(() => {
    const opener = openerRef.current;
    // The first field gets the focus, so the keyboard starts inside the window.
    const panel = panelRef.current;
    const first =
      panel?.querySelector<HTMLElement>(
        'input:not([type="checkbox"]), select, textarea'
      ) || panel;
    first?.focus();
    return () => {
      // Back to the button that opened the window, if it is still on the page.
      if (opener && opener.isConnected) opener.focus();
    };
  }, []);

  return createPortal(
    <div
      role="presentation"
      className="fixed inset-0 z-[1000] flex items-center justify-center bg-black/60 p-4"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && canClose) onClose();
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className="flex max-h-full outline-none w-full max-w-[720px] flex-col overflow-hidden rounded-xl border border-qsdm-border bg-qsdm-panel text-white shadow-qsdm-card"
      >
        <div className="flex items-center justify-between gap-3 border-b border-qsdm-border px-5 py-3">
          <div id={titleId} className="text-lg font-semibold">
            {title}
          </div>
          {canClose && (
            <button
              type="button"
              aria-label="Close"
              title="Close"
              onClick={onClose}
              className="flex h-8 w-8 items-center justify-center rounded-lg text-qsdm-text-2 transition hover:bg-white/10 hover:text-white"
            >
              <svg
                viewBox="0 0 16 16"
                className="h-4 w-4"
                aria-hidden="true"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
              >
                <path d="M3 3l10 10M13 3L3 13" />
              </svg>
            </button>
          )}
        </div>
        <div className="min-h-0 overflow-y-auto px-5 py-4">{children}</div>
      </div>
    </div>,
    document.body
  );
}
