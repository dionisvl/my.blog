import MarkdownIt from "markdown-it";

// Raw HTML is shown as text; images are off so a document cannot load third-party resources.
const markdown = new MarkdownIt({ html: false, linkify: true }).disable(
  "image"
);

export function renderLegalMarkdown(source: string): string {
  return markdown.render(source);
}

/** "Updated 2 December 2026 · version 3" in the page language, dated in Moscow time. */
export function formatLegalEdition(
  updatedAt: string,
  version: number,
  lang: "ru" | "en"
): string {
  const date = new Intl.DateTimeFormat(lang === "ru" ? "ru-RU" : "en-GB", {
    day: "numeric",
    month: "long",
    year: "numeric",
    timeZone: "Europe/Moscow",
  }).format(new Date(updatedAt));
  return lang === "ru"
    ? `Обновлено ${date} · версия ${version}`
    : `Updated ${date} · version ${version}`;
}

/** Plain text of the first paragraph, for the meta description. */
export function legalDescription(source: string, maxLength = 160): string {
  const first =
    source.split(/\n\s*\n/).find(block => block.trim() !== "") ?? "";
  const text = first
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[#*_`>]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  return text.length > maxLength
    ? `${text.slice(0, maxLength - 1).trimEnd()}…`
    : text;
}
