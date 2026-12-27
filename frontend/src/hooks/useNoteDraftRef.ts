import { useLayoutEffect, useRef } from "react";

// A failed save leaves the textarea mounted. Disabling the save button can
// send focus to the page, but readers may have moved to another control.
export function useNoteDraftRef(isSaving: boolean) {
  const draft = useRef<HTMLTextAreaElement>(null);
  const wasSaving = useRef(false);

  useLayoutEffect(() => {
    const editor = draft.current;
    const focus = document.activeElement;
    if (wasSaving.current && !isSaving && editor && focus !== editor && focus?.contains(editor)) {
      editor.focus({ preventScroll: true });
    }
    wasSaving.current = isSaving;
  }, [isSaving]);
  return draft;
}
