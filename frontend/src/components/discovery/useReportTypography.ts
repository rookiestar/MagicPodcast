import { useEffect, useMemo, useState } from "react";
import fontPackage from "lxgw-wenkai-screen-webfont/package.json";
import type { HomepageReport } from "@/types/discovery";

const fontPath = `/_next/static/report-wenkai/${fontPackage.version}`;
const fontWaitMs = 22_000;
// Limit the report faces to Han and East Asian punctuation. Loading more faces
// for the full report must not change previously displayed Latin text.
const reportRanges = [
  [0x2e80, 0x2fdf], [0x3000, 0x303f], [0x31c0, 0x31ef],
  [0x3400, 0x4dbf], [0x4e00, 0x9fff], [0xf900, 0xfaff],
  [0xfe10, 0xfe1f], [0xfe30, 0xfe4f], [0xff00, 0xffef], [0x20000, 0x323af],
];

interface FontSubset {
  file: string;
  range: string;
}

interface PreparedReport {
  report: HomepageReport;
  glyphs: Set<number>;
  families: string[];
  fontFailed: boolean;
}

let subsetRequest: Promise<FontSubset[]> | undefined;
const faceRequests = new Map<string, Promise<FontFace>>();

function reportGlyphs(text: string) {
  return [...new Set(Array.from(text, (char) => char.codePointAt(0)!))]
    .filter((point) => reportRanges.some(([first, last]) => point >= first && point <= last));
}

function chineseRanges(range: string) {
  return range.split(",").flatMap((entry) => {
    const [start, end = start] = entry.trim().slice(2).split("-");
    const first = Number.parseInt(start, 16);
    const last = Number.parseInt(end, 16);
    return reportRanges.flatMap(([allowedFirst, allowedLast]) => {
      const from = Math.max(first, allowedFirst);
      const to = Math.min(last, allowedLast);
      return from <= to ? [{ from, to }] : [];
    });
  });
}

async function loadReportFaces(glyphs: number[]) {
  subsetRequest ??= fetch(`${fontPath}/subsets.json`, { signal: AbortSignal.timeout(fontWaitMs) })
    .then((response) => {
      if (!response.ok) throw new Error("Unable to read the report font manifest");
      return response.json() as Promise<FontSubset[]>;
    })
    .catch((error) => {
      subsetRequest = undefined;
      throw error;
    });
  const subsets = await subsetRequest;
  return Promise.all(subsets.flatMap(({ file, range }) => {
    const ranges = chineseRanges(range);
    if (!ranges.some(({ from, to }) => glyphs.some((point) => point >= from && point <= to))) return [];
    // Each file has its own family. The CSS only names faces that already loaded.
    let request = faceRequests.get(file);
    if (!request) {
      const family = `ReportWenKai-${file.slice(0, -6)}`;
      const unicodeRange = ranges.map(({ from, to }) => `U+${from.toString(16)}-${to.toString(16)}`).join(", ");
      const face = new FontFace(family, `url("${fontPath}/${file}")`, { unicodeRange });
      request = face.load().catch((error) => {
        faceRequests.delete(file);
        throw error;
      });
      faceRequests.set(file, request);
    }
    return [request];
  }));
}

export function useReportTypography(report: HomepageReport | null, title: string, body: string) {
  const glyphs = useMemo(() => reportGlyphs(title + body), [title, body]);
  const [prepared, setPrepared] = useState<PreparedReport | null>(null);
  const visible = report && prepared?.report.id === report.id ? prepared : null;
  const ready = visible && glyphs.every((glyph) => visible.glyphs.has(glyph));

  useEffect(() => {
    if (!report || ready) return;

    let active = true;
    const finish = (faces?: FontFace[]) => {
      if (!active) return;
      active = false;
      window.clearTimeout(timeout);
      for (const face of faces ?? []) {
        if (!document.fonts.has(face)) document.fonts.add(face);
      }
      setPrepared({
        report,
        glyphs: new Set(glyphs),
        families: [...new Set([...(visible?.families ?? []), ...(faces ?? []).map((face) => face.family)])],
        fontFailed: !faces,
      });
    };
    const timeout = window.setTimeout(() => finish(), fontWaitMs);
    if (!glyphs.length) {
      finish([]);
    } else if (visible?.fontFailed || typeof FontFace !== "function" || !document.fonts?.add) {
      finish();
    } else {
      void loadReportFaces(glyphs).then(finish, () => finish());
    }

    return () => {
      active = false;
      window.clearTimeout(timeout);
    };
  }, [report, glyphs, ready, visible]);

  return {
    report: ready || !glyphs.length ? report : visible?.report ?? report,
    fontFamily: visible?.families.length ? visible.families.join(", ") : undefined,
    pending: Boolean(report && glyphs.length && !visible),
  };
}
