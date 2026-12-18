// Front parts shown on the site: the typed projection of GET /api/front-parts. This module has no imports, so the
// rules can be tested without Astro. The component keys must match the Go allowlist (internal/model/front_part.go).

export type FrontPartNotice = {
  component: string;
  title: string;
  text: string;
};

export const FRONT_PART_COMPONENTS = ["local.notice"] as const;

const MAX_PARTS = 20;
const TITLE_MAX = 120;
const TEXT_MAX = 500;

function isKnownComponent(value: unknown): value is string {
  return (
    typeof value === "string" &&
    (FRONT_PART_COMPONENTS as readonly string[]).includes(value)
  );
}

function withinLimit(value: string, max: number): boolean {
  const length = [...value].length;
  return length > 0 && length <= max;
}

/**
 * Keeps only what the site may render: known components, valid text, and one entry per component, in the order the API
 * sent. Anything else is dropped, so an unexpected or malformed answer renders as no components.
 */
export function parseFrontParts(raw: unknown): FrontPartNotice[] {
  if (!Array.isArray(raw)) return [];

  const out: FrontPartNotice[] = [];
  const seen = new Set<string>();
  for (const item of raw.slice(0, MAX_PARTS)) {
    if (typeof item !== "object" || item === null) continue;
    const { component, title, text } = item as Record<string, unknown>;
    if (!isKnownComponent(component) || seen.has(component)) continue;
    if (typeof title !== "string" || typeof text !== "string") continue;

    const cleanTitle = title.trim();
    const cleanText = text.trim();
    if (
      !withinLimit(cleanTitle, TITLE_MAX) ||
      !withinLimit(cleanText, TEXT_MAX)
    ) {
      continue;
    }
    seen.add(component);
    out.push({ component, title: cleanTitle, text: cleanText });
  }
  return out;
}
