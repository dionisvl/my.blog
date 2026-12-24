import assert from "node:assert/strict";
import { test } from "node:test";

import { blogPosting, jsonLd, updatedLater } from "../src/lib/article-schema.ts";

test("updatedLater compares UTC days", () => {
  assert.equal(
    updatedLater("2019-01-30T00:00:00Z", "2026-12-03T14:47:45Z"),
    true
  );
  assert.equal(
    updatedLater("2026-12-24T08:00:00Z", "2026-12-24T09:00:00Z"),
    false
  );
});

test("the posting keeps both dates and cannot close its script element", () => {
  const json = jsonLd(
    blogPosting({
      url: "https://example.com/en/post/a",
      headline: "</script><b>",
      description: "d",
      published: "2019-01-30T00:00:00Z",
      modified: "2026-12-03T14:47:45Z",
      siteUrl: "https://example.com",
    })
  );
  assert.equal(json.includes("<"), false);
  const parsed = JSON.parse(json);
  assert.equal(parsed.headline, "</script><b>");
  assert.equal(parsed.datePublished, "2019-01-30T00:00:00Z");
  assert.equal(parsed.dateModified, "2026-12-03T14:47:45Z");
  assert.equal("author" in parsed, false);
});
