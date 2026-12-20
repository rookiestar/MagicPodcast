"use client";

import { Children, isValidElement, useEffect, useMemo, useState } from "react";
import type { HTMLAttributes, ReactNode } from "react";
import {
  canPrepareEditorialFonts,
  editorialFontWaitMs,
  editorialGlyphs,
  editorialNewsreaderFamily,
  loadEditorialFonts,
  registerEditorialFaces,
} from "@/lib/editorialFonts";

const systemTitleFonts = 'Georgia, "Songti SC", "STKaiti", serif';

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

export function useEditorialTitleFonts(text: string, waitMs = editorialFontWaitMs, prepareFonts = true) {
  const glyphs = useMemo(() => editorialGlyphs(text), [text]);
  const hasLatin = /\p{Script=Latin}/u.test(text);
  const needsFonts = glyphs.length > 0 || hasLatin;
  const [prepared, setPrepared] = useState<{ text: string; family: string }>();
  const ready = !needsFonts || prepared?.text === text;

  useEffect(() => {
    if (ready || !prepareFonts) return;
    let active = true;
    const finish = (faces: FontFace[] = [], newsreader = false) => {
      if (!active) return;
      active = false;
      window.clearTimeout(timeout);
      registerEditorialFaces(faces);
      const fonts = faces.map((face) => face.family);
      if (newsreader) fonts.push(editorialNewsreaderFamily);
      setPrepared({ text, family: [...fonts, systemTitleFonts].join(", ") });
    };
    const timeout = window.setTimeout(() => finish(), waitMs);
    if (canPrepareEditorialFonts()) {
      void loadEditorialFonts(glyphs, hasLatin ? text : "")
        .then(([faces, newsreader]) => finish(faces, newsreader), () => finish());
    } else {
      finish();
    }
    return () => {
      active = false;
      window.clearTimeout(timeout);
    };
  }, [glyphs, hasLatin, prepareFonts, ready, text, waitMs]);

  return { pending: !ready, family: prepared?.text === text ? prepared.family : systemTitleFonts };
}

interface EditorialTitleProps extends HTMLAttributes<HTMLElement> {
  as?: "h1" | "h2" | "h3" | "h4" | "h5" | "h6" | "span" | "strong";
  text?: string;
  fontWaitMs?: number;
  prepareFonts?: boolean;
}

export default function EditorialTitle({ as: Tag = "span", text, children, style, fontWaitMs, prepareFonts, ...props }: EditorialTitleProps) {
  const typography = useEditorialTitleFonts(text ?? titleText(children), fontWaitMs, prepareFonts);
  return (
    <Tag
      {...props}
      data-editorial-title-pending={typography.pending || undefined}
      style={{ ...style, fontFamily: typography.family }}
    >
      {children ?? text}
    </Tag>
  );
}
