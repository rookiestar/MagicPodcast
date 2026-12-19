import { redirect } from "next/navigation";
import ImportPageClient from "./ImportPageClient";

// #696 M1：导入、同步、补录各自独立分区。旧地址 /import?tab=sync 仍指向
// 同步分区；其余参数不在此处理（客户端保留无关参数）。
export default async function ImportPage({ searchParams }: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const params = await searchParams;
  if (params.tab === "sync") {
    const query = new URLSearchParams();
    for (const [name, value] of Object.entries(params)) {
      if (name === "tab" || value === undefined) continue;
      for (const item of Array.isArray(value) ? value : [value]) query.append(name, item);
    }
    redirect(query.size ? `/sync?${query}` : "/sync");
  }
  return <ImportPageClient />;
}
