import type { HomepageReport } from "@/types/discovery";

const LONG_REPORT_LENGTH = 4000;
const OPENING_LENGTH = 2048;

export function getReportOpening(report: HomepageReport): HomepageReport | null {
  const content = report.content;
  if (!content || content.length <= LONG_REPORT_LENGTH) return null;

  const boundary = content.lastIndexOf("\n\n", OPENING_LENGTH);
  if (boundary < 0) return null;

  const opening = content.slice(0, boundary);
  // Leave complex openings intact. Link definitions and fenced blocks may
  // extend beyond the introductory paragraphs.
  if (/\[[^\]\n]+\](?!\()|^[ \t]{0,3}(?:```|~~~)/m.test(opening)) return null;
  const hasProse = opening.split(/\n\s*\n/).some((block) =>
    block.trim().length >= 24 && !/^(?:#|!\[| {4}|\t)/.test(block),
  );
  if (!hasProse) return null;

  return { ...report, content: opening, opening_only: true };
}
