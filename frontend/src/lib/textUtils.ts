/**
 * 文本处理工具函数
 */

/**
 * 从 HTML 文本中提取纯文本（用于列表预览）
 * @param html - HTML 字符串
 * @param maxLength - 最大长度（默认 100）
 * @param preserveWhitespace - 保留命中片段中的内部空白（默认 false）
 * @returns 纯文本，超过长度会截断并添加省略号
 */
export function stripHtml(
  html: string,
  maxLength: number = 100,
  preserveWhitespace: boolean = false,
): string {
  if (!html) return "";

  let text = "";

  if (typeof document === "undefined") {
    text = html
      .replace(/<script[\s\S]*?<\/script>/gi, " ")
      .replace(/<style[\s\S]*?<\/style>/gi, " ")
      .replace(/<noscript[\s\S]*?<\/noscript>/gi, " ")
      .replace(/<[^>]+>/g, " ");
  } else {
    // Template content is inert, including images, even during parsing.
    const template = document.createElement("template");
    template.innerHTML = html;
    const tmp = template.content;
    tmp.querySelectorAll("script, style, noscript").forEach((node) => {
      node.remove();
    });

    // 获取纯文本内容
    text = tmp.textContent || "";
  }

  // 清理多余的空白字符
  if (!preserveWhitespace) {
    text = text.replace(/\s+/g, " ");
  }
  text = text.trim();

  // 截断文本
  if (text.length > maxLength) {
    return truncateText(text, maxLength);
  }

  return text;
}

/**
 * 截断文本到指定长度
 * @param text - 原始文本
 * @param maxLength - 最大长度
 * @returns 截断后的文本
 */
export function truncateText(text: string, maxLength: number): string {
  if (!text) return "";
  if (text.length <= maxLength) return text;
  return text.substring(0, maxLength) + "...";
}
