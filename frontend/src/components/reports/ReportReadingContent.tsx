"use client";

import { useEffect, useMemo, useState, type CSSProperties } from "react";
import MarkdownViewer from "@/components/workflows/MarkdownViewer";
import { getReportOpening } from "@/lib/discoveryReportOpening";
import { useReportTypography } from "./useReportTypography";

export default function ReportReadingContent({ id, content }: { id: number; content: string }) {
  const report = useMemo(() => ({ id, content, opening_only: false }), [id, content]);
  const opening = useMemo(() => getReportOpening({ id, content }), [id, content]);
  const [full, setFull] = useState(false);
  const nextPreview = full ? report : opening ?? report;
  // Read the Latin repertoire from the report up front so expanding a report
  // does not change the font of punctuation in its opening headings.
  const latinText = useMemo(() => content.match(/\p{Script=Latin}/gu)?.join("") ?? "", [content]);
  const typography = useReportTypography(nextPreview, latinText, nextPreview.content);

  useEffect(() => {
    if (!opening || full || typography.pending) return;
    let followingFrame: number | undefined;
    const firstFrame = requestAnimationFrame(() => {
      followingFrame = requestAnimationFrame(() => setFull(true));
    });
    return () => {
      cancelAnimationFrame(firstFrame);
      if (followingFrame !== undefined) cancelAnimationFrame(followingFrame);
    };
  }, [full, opening, typography.pending]);

  const preview = typography.report ?? nextPreview;
  return (
    <div
      className="report-reading-content"
      data-font-pending={typography.pending || undefined}
      style={{
        "--report-wenkai": typography.fontFamily,
        "--report-newsreader": typography.newsreader,
      } as CSSProperties}
    >
      {typography.pending && (
        <p className="workflow-report-font-status" role="status">正在准备报告排版…</p>
      )}
      <MarkdownViewer
        content={preview.content}
        density="report"
        openingOnly={preview.opening_only}
        prepareHeadings={false}
        preserveLineBreaks
      />
      {preview.opening_only && !typography.pending && (
        <p className="workflow-report-history-loading" role="status">正在加载其余正文…</p>
      )}
    </div>
  );
}
