import Link from "next/link";

const sections = [
  { href: "/admin", label: "OpenAI 赠额" },
  { href: "/import", label: "导入" },
  { href: "/workflows", label: "工作流" },
] as const;

export function isManagementPath(pathname: string) {
  return sections.some(
    ({ href }) => pathname === href || pathname.startsWith(href + "/"),
  );
}

export default function ManagementNav({
  current,
}: {
  current: (typeof sections)[number]["href"];
}) {
  return (
    <nav aria-label="管理分区" className="editorial-tabs management-nav">
      {sections.map(({ href, label }) => (
        <Link
          key={href}
          href={href}
          prefetch={false}
          className={
            current === href ? "editorial-tab is-active" : "editorial-tab"
          }
          aria-current={current === href ? "page" : undefined}
        >
          {label}
        </Link>
      ))}
    </nav>
  );
}
