import { API_URL, API_KEY } from "astro:env/server";
import type {
  HomeResponse,
  PostResponse,
  TagResponse,
  CategoryResponse,
  SearchResponse,
  Post,
  LegalDocument,
} from "./types";
import { parseFrontParts, type FrontPartNotice } from "./frontparts";

export class ApiClientError extends Error {
  constructor(
    public readonly status: number,
    public readonly body: string,
    message: string
  ) {
    super(message);
    this.name = "ApiClientError";
  }
}

// Minimal view of Astro's APIContext: enough to forward/return cookies during SSR.
type CookieContext = {
  request: Request;
  response: { headers: Headers };
};

async function apiFetch<T>(
  path: string,
  init: RequestInit = {},
  ctx?: CookieContext
): Promise<T> {
  const url = `${API_URL}${path}`;
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "X-API-Key": API_KEY,
    ...(init.headers as Record<string, string>),
  };

  // Forward the browser cookies so Go's per-day view/like gates work behind SSR.
  const cookie = ctx?.request.headers.get("cookie");
  if (cookie) {
    headers["Cookie"] = cookie;
  }

  const res = await fetch(url, { ...init, headers });

  // Propagate Set-Cookie from Go back to the browser.
  const setCookie = res.headers.getSetCookie?.() ?? [];
  for (const value of setCookie) {
    ctx?.response.headers.append("Set-Cookie", value);
  }

  if (!res.ok) {
    const body = await res.text();
    throw new ApiClientError(res.status, body, `API ${res.status}: ${path}`);
  }

  return res.json() as Promise<T>;
}

// ---- Read endpoints ----

function langQuery(lang?: string): string {
  return lang ? `&lang=${encodeURIComponent(lang)}` : "";
}

const randomPostCache = new Map<string, { post: Post | null; at: number }>();

/** Random post for the footer, cached per language for a minute; a failed refresh keeps the last value. */
export async function getCachedRandomPost(lang = "en"): Promise<Post | null> {
  const hit = randomPostCache.get(lang);
  if (hit && Date.now() - hit.at < 60_000) return hit.post;
  const post = await getRandomPost(lang).catch(() => hit?.post ?? null);
  randomPostCache.set(lang, { post, at: Date.now() });
  return post;
}

export async function getRandomPost(lang?: string): Promise<Post | null> {
  const query = lang ? `?lang=${encodeURIComponent(lang)}` : "";
  // Decorative footer block: give up after a second rather than delay the page.
  const signal = AbortSignal.timeout(1000);
  return (
    await apiFetch<{ post: Post | null }>(`/api/random-post${query}`, {
      signal,
    })
  ).post;
}

export function getHome(page = 1, lang?: string): Promise<HomeResponse> {
  return apiFetch<HomeResponse>(`/api/?page=${page}${langQuery(lang)}`);
}

export function getPost(
  slug: string,
  ctx?: CookieContext,
  lang?: string
): Promise<PostResponse> {
  const query = lang ? `?lang=${encodeURIComponent(lang)}` : "";
  return apiFetch<PostResponse>(
    `/api/post/${encodeURIComponent(slug)}${query}`,
    {},
    ctx
  );
}

export function getTag(
  slug: string,
  page = 1,
  lang?: string
): Promise<TagResponse> {
  return apiFetch<TagResponse>(
    `/api/tag/${encodeURIComponent(slug)}?page=${page}${langQuery(lang)}`
  );
}

export function getCategory(
  slug: string,
  page = 1,
  lang?: string
): Promise<CategoryResponse> {
  return apiFetch<CategoryResponse>(
    `/api/category/${encodeURIComponent(slug)}?page=${page}${langQuery(lang)}`
  );
}

export function search(q: string, lang?: string): Promise<SearchResponse> {
  return apiFetch<SearchResponse>(
    `/api/search?q=${encodeURIComponent(q)}${langQuery(lang)}`
  );
}

/**
 * Enabled page components. Decorative: a slow, failed or malformed answer renders the page without components, and the
 * API never caches the answer, so a disabled component is gone on the next request.
 */
export async function getFrontParts(): Promise<FrontPartNotice[]> {
  try {
    return parseFrontParts(
      await apiFetch<unknown>("/api/front-parts", {
        signal: AbortSignal.timeout(400),
      })
    );
  } catch {
    return [];
  }
}

export function getLegalDocument(
  slug: string,
  lang: string
): Promise<LegalDocument> {
  return apiFetch<LegalDocument>(
    `/api/legal/${encodeURIComponent(slug)}?lang=${encodeURIComponent(lang)}`
  );
}

// ---- Write endpoints (called from Astro API routes) ----

export function postComment(body: {
  message: string;
  post_id: number;
  countMe: number;
  honeypot: string;
}): Promise<unknown> {
  return apiFetch("/api/comment", {
    method: "POST",
    body: JSON.stringify(body),
  });
}
