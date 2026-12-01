import type { APIRoute } from "astro";
import { API_KEY, API_URL } from "astro:env/server";

export const prerender = false;

export const POST: APIRoute = async ({ params, request }) => {
  const postId = params.postId;

  // Read body (may be empty) — forward as-is or default to empty object
  let bodyText = "";
  try {
    bodyText = await request.text();
  } catch {
    bodyText = "";
  }

  const upstream = await fetch(
    `${API_URL}/api/postlike/${encodeURIComponent(postId ?? "")}`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-API-Key": API_KEY,
        // Likes are keyed by the visitor IP; Go trusts this chain only from known proxies.
        ...(request.headers.get("x-forwarded-for")
          ? { "X-Forwarded-For": request.headers.get("x-forwarded-for")! }
          : {}),
      },
      body: bodyText || "{}",
    }
  );

  const text = await upstream.text();
  return new Response(text, {
    status: upstream.status,
    headers: { "Content-Type": "application/json" },
  });
};
