import { resolveApiBaseUrl } from "@/lib/apiBaseUrl";

// The normal rewrite times out while the subscription is still working.
export function expertAction(action: "chat" | "extract" | "rebuild") {
  return async (request: Request, context: { params: Promise<{ id: string }> }) => {
    const { id } = await context.params;
    if (!/^[1-9]\d*$/.test(id)) return new Response(null, { status: 400 });
    const headers = new Headers();
    for (const name of ["authorization", "cookie", "content-type", "sec-fetch-site", "x-forwarded-proto"]) {
      const value = request.headers.get(name);
      if (value) headers.set(name, value);
    }
    try {
      const result = await fetch(`${resolveApiBaseUrl(false)}/api/v1/experts/${id}/${action}`, {
        method: request.method,
        headers,
        cache: "no-store",
        signal: request.signal,
        body: request.method === "GET" ? undefined : await request.text(),
      });
      const output = new Headers({
        "Content-Type": "application/json",
        "Cache-Control": "private, no-store",
      });
      const cookie = result.headers.get("set-cookie");
      if (cookie) output.set("set-cookie", cookie);
      return new Response(result.body, { status: result.status, headers: output });
    } catch {
      return Response.json(
        { success: false, error: { message: "连接中断，请刷新核对处理状态。" } },
        { status: 502 },
      );
    }
  };
}
