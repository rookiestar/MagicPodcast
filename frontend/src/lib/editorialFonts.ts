import fontPackage from "lxgw-wenkai-screen-webfont/package.json";

const fontPath = `/_next/static/report-wenkai/${fontPackage.version}`;
export const editorialFontWaitMs = 22_000;
export const editorialNewsreaderFamily = '"Report Newsreader"';
// Limit the report faces to Han and East Asian punctuation. Loading more faces
// for the full report must not change previously displayed Latin text.
const reportRanges = [
  [0x2e80, 0x2fdf], [0x3000, 0x303f], [0x31c0, 0x31ef],
  [0x3400, 0x4dbf], [0x4e00, 0x9fff], [0xf900, 0xfaff],
  [0xfe10, 0xfe1f], [0xfe30, 0xfe4f], [0xff00, 0xffef], [0x20000, 0x323af],
];

interface FontSubsetManifestEntry {
  file: string;
  range: string;
}

let subsetRequest: Promise<ReturnType<typeof prepareSubsets>> | undefined;
const faceRequests = new Map<string, Promise<FontFace>>();

export function editorialGlyphs(text: string) {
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

function prepareSubsets(manifest: FontSubsetManifestEntry[]) {
  return manifest.map(({ file, range }) => {
    const ranges = chineseRanges(range);
    return {
      file,
      ranges,
      unicodeRange: ranges.map(({ from, to }) => `U+${from.toString(16)}-${to.toString(16)}`).join(", "),
    };
  });
}

async function loadWenKai(glyphs: number[]) {
  subsetRequest ??= fetch(`${fontPath}/subsets.json`, { signal: AbortSignal.timeout(editorialFontWaitMs) })
    .then((response) => {
      if (!response.ok) throw new Error("Unable to read the report font manifest");
      return response.json() as Promise<FontSubsetManifestEntry[]>;
    })
    .then(prepareSubsets)
    .catch((error) => {
      subsetRequest = undefined;
      throw error;
    });
  const subsets = await subsetRequest;
  return Promise.all(subsets.flatMap(({ file, ranges, unicodeRange }) => {
    if (!ranges.some(({ from, to }) => glyphs.some((point) => point >= from && point <= to))) return [];
    // Each file has its own family. The CSS only names faces that already loaded.
    let request = faceRequests.get(file);
    if (!request) {
      const family = `ReportWenKai-${file.slice(0, -6)}`;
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

async function loadNewsreader(titles: string) {
  try {
    const faces = await document.fonts.load(`650 16px ${editorialNewsreaderFamily}`, titles);
    return faces.length > 0;
  } catch {
    return false;
  }
}

export function canPrepareEditorialFonts() {
  return typeof FontFace === "function" && typeof document.fonts?.add === "function";
}

export function loadEditorialFonts(glyphs: number[], latinText: string, newsreader?: boolean) {
  return Promise.all([
    glyphs.length ? loadWenKai(glyphs) : [],
    newsreader ?? (latinText ? loadNewsreader(latinText) : undefined),
  ]);
}

export function registerEditorialFaces(faces: FontFace[]) {
  for (const face of faces) {
    if (!document.fonts.has(face)) document.fonts.add(face);
  }
}
