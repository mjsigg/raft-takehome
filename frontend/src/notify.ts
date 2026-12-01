import { useEffect } from 'react';

// Any component can report a failed server request; App shows it as a pop-up.
export const SERVER_ERROR_EVENT = 'server-error';
export interface ServerErrorDetail { label: string; message: string }

export function reportServerError(label: string, message: string) {
  window.dispatchEvent(new CustomEvent<ServerErrorDetail>(SERVER_ERROR_EVENT, { detail: { label, message } }));
}

// Reports an error held in state each time it is set. Clear the state before retrying.
export function useServerErrorPopup(label: string, message: string) {
  useEffect(() => {
    if (message) reportServerError(label, message);
  }, [label, message]);
}
