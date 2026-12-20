"use client";

import { Children, isValidElement, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { HTMLAttributes, ReactNode } from "react";
import {
  canPrepareEditorialFonts,
  editorialFontWaitMs,
  editorialGlyphs,
  editorialNewsreaderFamily,
  loadEditorialFonts,
  registerEditorialFaces,
} from "@/lib/editorialFonts";

import { useViewportIntersection } from "@/hooks/useViewportIntersection";

const systemTitleFonts = 'Georgia, "Songti SC", "STKaiti", serif';
const collectionTitleFamilies = new Map<string, string>();

function titleText(children: ReactNode): string {
  return Children.map(children, (child) => {
    if (typeof child === "string" || typeof child === "number") return String(child);
    if (isValidElement<{ children?: ReactNode; "aria-hidden"?: boolean | string }>(child) &&
        child.props["aria-hidden"] !== true && child.props["aria-hidden"] !== "true") {
      return titleText(child.props.children);
    }
    return "";
  })?.join("") ?? "";
}

export const pageTitleFontWaitMs = 350;

export function useEditorialTitleFonts(text: string, waitMs = editorialFontWaitMs, prepareFonts = true, collectionList = false) {
  const glyphs = useMemo(() => editorialGlyphs(text), [text]);
  const hasLatin = /\p{Script=Latin}/u.test(text);
  const needsFonts = glyphs.length > 0 || hasLatin;
  const [prepared, setPrepared] = useState<{ text: string; family: string }>();
  const family = prepared?.text === text
    ? prepared.family
    : collectionList ? collectionTitleFamilies.get(text) : undefined;
  const ready = !needsFonts || family !== undefined;

  useEffect(() => {
    if (ready || !prepareFonts) return;
    const fontLoad = collectionList ? new AbortController() : undefined;
    let active = true;
    const finish = (faces: FontFace[] = [], newsreader = false, reason?: DOMException) => {
      if (!active) return;
      active = false;
      window.clearTimeout(timeout);
      fontLoad?.abort(reason);
      registerEditorialFaces(faces);
      const fonts = faces.map((face) => face.family);
      if (newsreader) fonts.push(editorialNewsreaderFamily);
      let chosenFamily = [...fonts, systemTitleFonts].join(", ");
      if (collectionList) {
        // Restore the title as it appeared before opening a detail in this document.
        chosenFamily = collectionTitleFamilies.get(text) ?? chosenFamily;
        collectionTitleFamilies.set(text, chosenFamily);
      }
      setPrepared({ text, family: chosenFamily });
    };
    const timeout = window.setTimeout(() => {
      finish([], false, new DOMException("Title font preparation timed out", "TimeoutError"));
    }, waitMs);
    if (canPrepareEditorialFonts()) {
      void loadEditorialFonts(glyphs, hasLatin ? text : "", undefined, fontLoad?.signal)
        .then(([faces, newsreader]) => finish(faces, newsreader), () => finish());
    } else {
      finish();
    }
    return () => {
      active = false;
      window.clearTimeout(timeout);
      fontLoad?.abort();
    };
  }, [collectionList, glyphs, hasLatin, prepareFonts, ready, text, waitMs]);

  return { pending: !ready, family: family ?? systemTitleFonts };
}

interface EditorialTitleProps extends HTMLAttributes<HTMLElement> {
  as?: "h1" | "h2" | "h3" | "h4" | "h5" | "h6" | "span" | "strong";
  text?: string;
  fontWaitMs?: number;
  prepareFonts?: boolean;
  collectionList?: boolean;
  visibleListTitle?: boolean;
}

export default function EditorialTitle({ as: Tag = "span", text, children, style, fontWaitMs, prepareFonts, collectionList, visibleListTitle = false, ...props }: EditorialTitleProps) {
  const titleRef = useRef<HTMLElement | null>(null);
  const attachTitle = useCallback((node: HTMLElement | null) => { titleRef.current = node; }, []);
  const visible = useViewportIntersection(titleRef, visibleListTitle);
  const typography = useEditorialTitleFonts(
    text ?? titleText(children),
    visibleListTitle ? Math.min(fontWaitMs ?? pageTitleFontWaitMs, pageTitleFontWaitMs) : fontWaitMs,
    prepareFonts !== false && (!visibleListTitle || visible),
    collectionList || visibleListTitle,
  );
  return (
    <Tag
      {...props}
      ref={visibleListTitle ? attachTitle : undefined}
      data-editorial-title-pending={typography.pending || undefined}
      style={{ ...style, fontFamily: typography.family }}
    >
      {children ?? text}
    </Tag>
  );
}
