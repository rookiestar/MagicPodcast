import { useEffect, useMemo, useState } from "react";
import {
  canPrepareEditorialFonts,
  editorialGlyphs,
  editorialNewsreaderFamily,
  loadEditorialFonts,
  registerEditorialFaces,
} from "@/lib/editorialFonts";

// Keep a single font decision for the visible report instead of swapping it mid-read.
const reportFontDisplayBudgetMs = 400;

interface PreparedReport<T> {
  report: T;
  glyphs: Set<number>;
  families: string[];
  fontFailed: boolean;
  newsreader?: boolean;
}

export function useReportTypography<T extends { id: number }>(report: T | null, titles: string, body: string) {
  const glyphs = useMemo(() => editorialGlyphs(titles + body), [titles, body]);
  const hasLatinTitle = /\p{Script=Latin}/u.test(titles);
  const needsFonts = glyphs.length > 0 || hasLatinTitle;
  const [prepared, setPrepared] = useState<PreparedReport<T> | null>(null);
  const visible = report && prepared?.report.id === report.id ? prepared : null;
  const ready = visible &&
    (!hasLatinTitle || visible.newsreader !== undefined) &&
    glyphs.every((glyph) => visible.glyphs.has(glyph));

  useEffect(() => {
    if (!report || ready) return;

    let active = true;
    const finish = (faces?: FontFace[], newsreader = visible?.newsreader) => {
      if (!active) return;
      active = false;
      window.clearTimeout(timeout);
      registerEditorialFaces(faces ?? []);
      setPrepared({
        report,
        glyphs: new Set(glyphs),
        families: [...new Set([...(visible?.families ?? []), ...(faces ?? []).map((face) => face.family)])],
        fontFailed: !faces,
        newsreader: newsreader ?? (hasLatinTitle ? false : undefined),
      });
    };
    const timeout = window.setTimeout(() => finish(), reportFontDisplayBudgetMs);
    if (!needsFonts) {
      finish([]);
    } else if (visible?.fontFailed || !canPrepareEditorialFonts()) {
      finish();
    } else {
      void loadEditorialFonts(glyphs, hasLatinTitle ? titles : "", visible?.newsreader)
        .then(([faces, newsreader]) => finish(faces, newsreader), () => finish());
    }

    return () => {
      active = false;
      window.clearTimeout(timeout);
    };
  }, [report, glyphs, hasLatinTitle, needsFonts, ready, titles, visible]);

  return {
    report: ready || !needsFonts ? report : visible?.report ?? report,
    fontFamily: visible?.families.length ? visible.families.join(", ") : undefined,
    newsreader: visible?.newsreader ? editorialNewsreaderFamily : undefined,
    pending: Boolean(report && needsFonts && !visible),
  };
}
