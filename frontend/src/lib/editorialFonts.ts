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

type WenKaiSubset = ReturnType<typeof prepareSubsets>[number];

interface CollectionFaceRequest {
  subset: WenKaiSubset;
  controller: AbortController;
  promise: Promise<FontFace>;
  resolve: (face: FontFace) => void;
  reject: (reason: unknown) => void;
  readers: number;
  started: boolean;
}

// Leave room on HTTP/1.1 connections for images and subsequent navigation.
const collectionFontConcurrency = 4;
const collectionFontRetryMs = 2500;
const collectionFontRetryKey = `magicpodcast:collection-title-font-timeouts:${fontPackage.version}`;
let collectionFontTimeouts: Map<string, number> | undefined;

function recentCollectionFontTimeouts() {
  if (!collectionFontTimeouts) {
    collectionFontTimeouts = new Map();
    try {
      const stored: unknown = JSON.parse(sessionStorage.getItem(collectionFontRetryKey) ?? "[]");
      if (Array.isArray(stored)) {
        for (const entry of stored) {
          if (Array.isArray(entry) && typeof entry[0] === "string" &&
              typeof entry[1] === "number" && entry[1] > Date.now()) {
            collectionFontTimeouts.set(entry[0], entry[1]);
          }
        }
      }
    } catch {
      // Use the in-memory record when session storage is unavailable.
    }
  }
  return collectionFontTimeouts;
}

function rememberCollectionFontTimeout(file: string) {
  const recent = recentCollectionFontTimeouts();
  recent.set(file, Date.now() + collectionFontRetryMs);
  try {
    sessionStorage.setItem(collectionFontRetryKey, JSON.stringify([...recent]));
  } catch {
    // The fallback must remain usable without browser storage.
  }
}

const collectionFaceRequests = new Map<string, CollectionFaceRequest>();
const collectionFaceQueue: CollectionFaceRequest[] = [];
let activeCollectionFonts = 0;

function makeWenKaiFace(subset: WenKaiSubset, source: string | ArrayBuffer) {
  return new FontFace(`ReportWenKai-${subset.file.slice(0, -6)}`, source, {
    unicodeRange: subset.unicodeRange,
  });
}

async function loadCollectionFace(job: CollectionFaceRequest) {
  const { subset, controller } = job;
  try {
    // Loading a URL-backed FontFace cannot be canceled. Fetch the same
    // cacheable asset explicitly so a title can release its network work.
    const response = await fetch(`${fontPath}/${subset.file}`, { signal: controller.signal });
    if (!response.ok) throw new Error("Unable to read the collection title font");
    const buffer = await response.arrayBuffer();
    controller.signal.throwIfAborted();
    const face = await makeWenKaiFace(subset, buffer).load();
    controller.signal.throwIfAborted();
    if (!faceRequests.has(subset.file)) faceRequests.set(subset.file, Promise.resolve(face));
    job.resolve(face);
  } catch (error) {
    job.reject(error);
  } finally {
    if (collectionFaceRequests.get(subset.file) === job) collectionFaceRequests.delete(subset.file);
    activeCollectionFonts -= 1;
    drainCollectionFaceQueue();
  }
}

function drainCollectionFaceQueue() {
  while (activeCollectionFonts < collectionFontConcurrency && collectionFaceQueue.length > 0) {
    const job = collectionFaceQueue.shift()!;
    if (job.controller.signal.aborted) continue;
    job.started = true;
    activeCollectionFonts += 1;
    void loadCollectionFace(job);
  }
}

function requestCollectionFace(subset: WenKaiSubset, signal: AbortSignal) {
  if (signal.aborted) return Promise.reject(signal.reason);
  const cached = faceRequests.get(subset.file);
  if (cached) return cached;

  let job = collectionFaceRequests.get(subset.file);
  if (!job) {
    let resolve!: CollectionFaceRequest["resolve"];
    let reject!: CollectionFaceRequest["reject"];
    const promise = new Promise<FontFace>((accept, fail) => {
      resolve = accept;
      reject = fail;
    });
    job = { subset, controller: new AbortController(), promise, resolve, reject, readers: 0, started: false };
    collectionFaceRequests.set(subset.file, job);
    collectionFaceQueue.push(job);
    queueMicrotask(drainCollectionFaceQueue);
  }
  const shared = job;
  shared.readers += 1;

  return new Promise<FontFace>((resolve, reject) => {
    function release() {
      signal.removeEventListener("abort", abort);
      shared.readers -= 1;
      if (shared.readers !== 0 || collectionFaceRequests.get(subset.file) !== shared) return;
      collectionFaceRequests.delete(subset.file);
      if (shared.started && signal.reason?.name === "TimeoutError") {
        rememberCollectionFontTimeout(subset.file);
      }
      shared.controller.abort();
      if (!shared.started) shared.reject(signal.reason);
    }

    function abort() {
      release();
      reject(signal.reason);
    }

    signal.addEventListener("abort", abort, { once: true });
    void shared.promise.then((face) => {
      if (signal.aborted) return;
      release();
      resolve(face);
    }, (error) => {
      if (signal.aborted) return;
      release();
      reject(error);
    });
  });
}

async function loadWenKai(glyphs: number[], collectionSignal?: AbortSignal) {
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
  collectionSignal?.throwIfAborted();
  const selected = subsets.filter(({ ranges }) =>
    ranges.some(({ from, to }) => glyphs.some((point) => point >= from && point <= to)),
  );
  if (collectionSignal) {
    // A quick reopen in this tab should not wait through the same slow
    // download again. A successful face always takes precedence.
    const timeouts = recentCollectionFontTimeouts();
    if (selected.some(({ file }) => !faceRequests.has(file) && (timeouts.get(file) ?? 0) > Date.now())) {
      throw new DOMException("Collection title font recently timed out", "TimeoutError");
    }
    return Promise.all(selected.map((subset) => requestCollectionFace(subset, collectionSignal)));
  }
  return Promise.all(selected.map((subset) => {
    const { file } = subset;
    // Each file has its own family. The CSS only names faces that already loaded.
    let request = faceRequests.get(file);
    if (!request) {
      const face = makeWenKaiFace(subset, `url("${fontPath}/${file}")`);
      request = face.load().catch((error) => {
        faceRequests.delete(file);
        throw error;
      });
      faceRequests.set(file, request);
    }
    return request;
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

export function loadEditorialFonts(
  glyphs: number[], latinText: string, newsreader?: boolean, collectionSignal?: AbortSignal,
) {
  return Promise.all([
    glyphs.length ? loadWenKai(glyphs, collectionSignal) : [],
    newsreader ?? (latinText ? loadNewsreader(latinText) : undefined),
  ]);
}

export function registerEditorialFaces(faces: FontFace[]) {
  for (const face of faces) {
    if (!document.fonts.has(face)) document.fonts.add(face);
  }
}
