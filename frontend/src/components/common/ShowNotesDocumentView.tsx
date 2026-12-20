"use client";

import type { ReactNode } from "react";
import RichText from "@/components/RichText";
import MarkdownViewer from "@/components/workflows/MarkdownViewer";
import type { RichTextDensity } from "@/lib/typography";
import type { ShowNotesDocument } from "@/types/showNotes";

interface ShowNotesDocumentViewProps {
  document: ShowNotesDocument;
  className?: string;
  density?: RichTextDensity;
  emptyFallback?: ReactNode;
  showImages?: boolean;
}

export function ShowNotesDocumentView({
  document,
  className,
  density = "reading",
  emptyFallback = null,
  showImages = true,
}: ShowNotesDocumentViewProps) {
  if (!document.content.trim()) return <>{emptyFallback}</>;

  return document.format === "html" ? (
    <RichText
      html={document.content}
      className={className}
      density={density}
      showImages={showImages}
      preserveLineBreaks
    />
  ) : (
    <MarkdownViewer
      content={document.content}
      className={className}
      density={density}
      showImages={showImages}
      preserveLineBreaks
    />
  );
}
