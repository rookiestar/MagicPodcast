"use client";

import React, { useMemo } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkBreaks from "remark-breaks";
import remarkGfm from "remark-gfm";
import type { ListItem, Root, ThematicBreak } from "mdast";
import PlainImage from "@/components/ui/PlainImage";
import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  getSafeImageSource,
  isSafeInlineImageData,
  sanitizeContentUrl,
} from "@/lib/imageSourcePolicy";
import { sanitizeMarkdownSource } from "@/lib/contentSanitizer";
import {
  getOptimizedImageUrl,
  RICH_TEXT_IMAGE_WIDTH,
} from "@/lib/imageOptimization";
import {
  getRichTextClassName,
  type RichTextDensity,
} from "@/lib/typography";

interface MarkdownViewerProps {
  content: string;
  className?: string;
  density?: RichTextDensity;
  openingOnly?: boolean;
  compactOpening?: boolean;
  summaryOpening?: boolean;
  normalizeThematicBreaks?: boolean;
  preserveLineBreaks?: boolean;
  prepareHeadings?: boolean;
  showImages?: boolean;
  renderImage?: (image: {
    src: string;
    alt: string;
  }) => React.ReactNode | undefined;
}

interface OpeningOptions {
  compact: boolean;
  summary: boolean;
}

function shortenSummary(block: Root["children"][number] | ListItem) {
  if (block.type === "list" || block.type === "listItem") {
    block.children.forEach(shortenSummary);
    return;
  }
  if (block.type !== "paragraph") return;
  // A following section label can share the last line of a list item.
  const parts = block.children;
  if (parts.at(-1)?.type === "strong" && parts.at(-2)?.type === "break") {
    parts.splice(-2);
  }

  // Keep inline formatting and links intact when cutting at a sentence boundary.
  let length = 0;
  for (const [index, child] of block.children.entries()) {
    if (child.type !== "text") continue;
    for (const match of child.value.matchAll(/[。！？]|[.!?](?=\s|$)/g)) {
      const end = match.index + 1;
      if (length + end < 200) continue;
      const closing = child.value.slice(end).match(/^[”’」』）"']*/)?.[0] ?? "";
      child.value = child.value.slice(0, end) + closing;
      block.children.length = index + 1;
      return;
    }
    length += child.value.length;
  }
}

function remarkOpeningOnly({ compact, summary }: OpeningOptions) {
  return (tree: Root) => {
    let end = tree.children.findIndex((block) =>
      block.type !== "heading" &&
      block.type !== "definition" &&
      block.type !== "thematicBreak" &&
      (block.type !== "paragraph" || block.children.some((child) => child.type !== "image")),
    );
    if (end === -1) return;

    const opening = tree.children[end];
    if (summary && opening.type === "paragraph" &&
        opening.children.every((child) => child.type === "strong" || child.type === "break")) {
      const next = tree.children.findIndex((block, index) =>
        index > end && (block.type === "paragraph" || block.type === "list"),
      );
      if (next !== -1) end = next;
    }

    const firstBlock = tree.children[end];
    if (compact && firstBlock.type === "list" && firstBlock.children.length > 0) {
      const firstItem = firstBlock.children[0];
      firstBlock.children = [{
        ...firstItem,
        children: firstItem.children.slice(0, 2).map((block) =>
          block.type === "list" ? { ...block, children: block.children.slice(0, 1) } : block,
        ),
      }];
    }

    if (summary) shortenSummary(firstBlock);

    // Reference links in the opening may be defined at the end of the report.
    tree.children = [
      ...tree.children.slice(0, end + 1),
      ...tree.children.slice(end + 1).filter((block) =>
        block.type === "definition" || block.type === "footnoteDefinition",
      ),
    ];
  };
}

function remarkNormalizeThematicBreaks() {
  return (tree: Root) => {
    const children: Root["children"] = [];
    let hasContent = false;
    let pendingBreak: ThematicBreak | undefined;

    for (const block of tree.children) {
      if (block.type === "thematicBreak") {
        if (hasContent) pendingBreak ??= block;
        continue;
      }
      if (block.type !== "definition" && block.type !== "footnoteDefinition") {
        // Keep a divider only when report content follows it.
        if (pendingBreak) children.push(pendingBreak);
        pendingBreak = undefined;
        hasContent = true;
      }
      children.push(block);
    }
    tree.children = children;
  };
}

const MarkdownLink: Components["a"] = ({ href, children }) => {
  const safeHref = sanitizeContentUrl(href);
  if (!safeHref) return <span>{children}</span>;
  return (
    <a href={safeHref} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
};

const editorialHeadings = Object.fromEntries(
  (["h1", "h2", "h3", "h4", "h5", "h6"] as const).map((tag) => [
    tag,
    ({ children, id, className }: React.ComponentPropsWithoutRef<"h1">) => (
      <EditorialTitle as={tag} id={id} className={className}>{children}</EditorialTitle>
    ),
  ]),
);

export default function MarkdownViewer({
  content,
  className = "",
  density = "reading",
  openingOnly = false,
  compactOpening = false,
  summaryOpening = false,
  normalizeThematicBreaks = false,
  preserveLineBreaks = false,
  prepareHeadings = true,
  showImages = true,
  renderImage,
}: MarkdownViewerProps) {
  // 预处理：提取所有二维码的base64数据并替换为占位符
  const { qrCodesList, cleanedContent } = useMemo(() => {
    const list: string[] = [];
    const regex = /!\[二维码\]\(data:image\/png;base64,([a-zA-Z0-9+/=]+)\)/g;

    // 替换所有二维码语法为占位符
    const cleaned = content.replace(regex, (_, base64) => {
      const inlineData = `data:image/png;base64,${base64}`;
      if (!isSafeInlineImageData(inlineData)) {
        return "";
      }
      list.push(base64);
      return `![二维码](qr-placeholder-${list.length - 1})`;
    });

    return {
      qrCodesList: list,
      cleanedContent: sanitizeMarkdownSource(cleaned),
    };
  }, [content]);

  return (
    <div className={getRichTextClassName(density, className)}>
      <ReactMarkdown
        remarkPlugins={[
          remarkGfm,
          ...(preserveLineBreaks ? [remarkBreaks] : []),
          ...(openingOnly || compactOpening
            ? [[remarkOpeningOnly, { compact: compactOpening, summary: summaryOpening }] as [typeof remarkOpeningOnly, OpeningOptions]]
            : []),
          ...(normalizeThematicBreaks ? [remarkNormalizeThematicBreaks] : []),
        ]}
        urlTransform={(url) => sanitizeContentUrl(url)}
        components={{
          ...(prepareHeadings ? editorialHeadings : {}),
          img: ({ src, alt, ...props }) => {
            if (!showImages) return null;
            // 处理二维码占位符
            if (alt === "二维码" && src?.includes("qr-placeholder-")) {
              const match = src.match(/qr-placeholder-(\d+)/);
              if (match) {
                const index = parseInt(match[1], 10);
                const base64 = qrCodesList[index];

                if (base64 && isSafeInlineImageData(`data:image/png;base64,${base64}`)) {
                  return (
                    <PlainImage
                      src={`data:image/png;base64,${base64}`}
                      alt="二维码"
                      width="128"
                      height="128"
                      loading="lazy"
                      decoding="async"
                      className="inline-block mx-2"
                      style={{
                        cursor: "pointer",
                        display: "inline-block",
                        margin: "4px",
                      }}
                    />
                  );
                }
              }
            }
            // 其他图片正常渲染
            const imageSrc = typeof src === "string" ? src : "";
            if (!getSafeImageSource(imageSrc)) {
              return null;
            }
            const customImage = renderImage?.({
              src: imageSrc,
              alt: alt || "",
            });
            if (customImage !== undefined) {
              return customImage;
            }
            const safeImageSrc = getOptimizedImageUrl(
              imageSrc,
              RICH_TEXT_IMAGE_WIDTH,
            );
            if (!safeImageSrc) {
              return null;
            }
            return (
              <PlainImage
                src={safeImageSrc}
                alt={alt || ""}
                loading="lazy"
                decoding="async"
                className="my-3 max-w-full rounded-lg"
                {...props}
              />
            );
          },
          a: MarkdownLink,
        }}
      >
        {cleanedContent}
      </ReactMarkdown>
    </div>
  );
}
