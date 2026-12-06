import { fireEvent, render, screen } from '@testing-library/react';
import React, { useState } from 'react';

import { QsdmWalletDialog } from './QsdmWalletDialog';

// jsdom does no layout, so every element reports no boxes; the dialog leaves
// out controls without boxes (hidden ones), so give every element one box here.
const realGetClientRects = HTMLElement.prototype.getClientRects;
beforeAll(() => {
  HTMLElement.prototype.getClientRects = function getClientRects() {
    return [{}] as unknown as DOMRectList;
  };
});
afterAll(() => {
  HTMLElement.prototype.getClientRects = realGetClientRects;
});

function Harness({ canClose = true }: { canClose?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <div>
      <button type="button">Before</button>
      <button type="button" onClick={() => setOpen(true)}>
        Open Window
      </button>
      {open && (
        <QsdmWalletDialog
          title="Test Window"
          canClose={canClose}
          onClose={() => setOpen(false)}
        >
          <input aria-label="First field" />
          <button type="button">Last Action</button>
        </QsdmWalletDialog>
      )}
    </div>
  );
}

const openWindow = () => {
  const opener = screen.getByRole('button', { name: 'Open Window' });
  opener.focus();
  fireEvent.click(opener);
  return opener;
};

describe('QsdmWalletDialog', () => {
  it('is a modal dialog named by its title, with the focus on its first field', () => {
    render(<Harness />);
    openWindow();
    const dialog = screen.getByRole('dialog', { name: 'Test Window' });
    expect(dialog).toHaveAttribute('aria-modal', 'true');
    expect(document.activeElement).toBe(
      screen.getByRole('textbox', { name: 'First field' })
    );
  });

  it('keeps Tab and Shift+Tab inside the window', () => {
    render(<Harness />);
    openWindow();
    const close = screen.getByRole('button', { name: 'Close' });
    const last = screen.getByRole('button', { name: 'Last Action' });

    // Tab on the last control goes to the first one (the Close button).
    last.focus();
    fireEvent.keyDown(last, { key: 'Tab' });
    expect(document.activeElement).toBe(close);

    // Shift+Tab on the first control goes to the last one.
    fireEvent.keyDown(close, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(last);

    // With the focus outside the window, Tab brings it back inside.
    screen.getByRole('button', { name: 'Before', hidden: true }).focus();
    fireEvent.keyDown(document.activeElement as Element, { key: 'Tab' });
    expect(document.activeElement).toBe(close);
  });

  it('gives the focus back to the button that opened it, after Close or Escape', () => {
    render(<Harness />);
    let opener = openWindow();
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(opener);

    opener = openWindow();
    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(opener);
  });

  it('closes on a click outside, and not on a click inside', () => {
    render(<Harness />);
    openWindow();
    const dialog = screen.getByRole('dialog', { name: 'Test Window' });
    fireEvent.mouseDown(dialog);
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    fireEvent.mouseDown(dialog.parentElement as HTMLElement);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('cannot be closed while canClose is false, and still keeps Tab inside', () => {
    render(<Harness canClose={false} />);
    openWindow();
    const dialog = screen.getByRole('dialog', { name: 'Test Window' });
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull();
    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' });
    fireEvent.mouseDown(dialog.parentElement as HTMLElement);
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    const field = screen.getByRole('textbox', { name: 'First field' });
    const last = screen.getByRole('button', { name: 'Last Action' });
    fireEvent.keyDown(last, { key: 'Tab' });
    expect(document.activeElement).toBe(field);
    fireEvent.keyDown(field, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(last);
  });
});
