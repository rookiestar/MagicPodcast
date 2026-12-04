import { readFile } from "node:fs/promises";
import { join } from "node:path";
import fontPackage from "lxgw-wenkai-screen-webfont/package.json";

const fontDirectory = join(process.cwd(), "node_modules", "lxgw-wenkai-screen-webfont");
const cacheControl = "public, max-age=31536000, immutable";

async function readSubsets() {
  const css = await readFile(join(fontDirectory, "lxgwwenkaigbscreen.css"), "utf8");
  const subsets = Array.from(
    css.matchAll(/src: url\('\.\/files\/(lxgwwenkaigbscreen-subset-\d+\.woff2)'\)[^\n]*\n\s*unicode-range: ([^;\r\n]+)/g),
    ([, file, range]) => ({ file, range }),
  );
  if (subsets.length === 0 || subsets.length !== css.split("@font-face").length - 1) {
    throw new Error("Unable to read the WenKai font subsets");
  }
  return subsets;
}

let subsets: ReturnType<typeof readSubsets> | undefined;

export async function GET(
  _request: Request,
  { params }: { params: Promise<{ version: string; asset: string }> },
) {
  const { version, asset } = await params;
  if (version !== fontPackage.version) return new Response(null, { status: 404 });

  if (asset === "subsets.json") {
    subsets ??= readSubsets().catch((error) => {
      subsets = undefined;
      throw error;
    });
    return Response.json(await subsets, { headers: { "Cache-Control": cacheControl } });
  }
  if (!/^lxgwwenkaigbscreen-subset-\d+\.woff2$/.test(asset)) {
    return new Response(null, { status: 404 });
  }
  try {
    const font = await readFile(join(fontDirectory, "files", asset));
    return new Response(new Uint8Array(font), {
      headers: { "Content-Type": "font/woff2", "Cache-Control": cacheControl },
    });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") {
      return new Response(null, { status: 404 });
    }
    throw error;
  }
}
