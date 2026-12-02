import assert from "node:assert/strict";
import { describe, it } from "node:test";

import {
  formatLegalEdition,
  legalDescription,
  renderLegalMarkdown,
} from "../src/lib/legal.ts";

describe("renderLegalMarkdown", () => {
  it("renders paragraphs and links", () => {
    const html = renderLegalMarkdown(
      "First.\n\nContact: [info@example.com](mailto:info@example.com) or [Telegram](https://t.me/x)"
    );
    assert.match(html, /<p>First\.<\/p>/);
    assert.match(html, /<a href="mailto:info@example.com">info@example.com<\/a>/);
    assert.match(html, /<a href="https:\/\/t\.me\/x">Telegram<\/a>/);
    assert.doesNotMatch(html, /target=/);
  });

  it("escapes raw HTML and drops script links", () => {
    const html = renderLegalMarkdown(
      '<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))'
    );
    assert.doesNotMatch(html, /<script|<img/);
    assert.match(html, /&lt;script&gt;/);
    assert.doesNotMatch(html, /href="javascript:/);
  });

  it("links bare URLs", () => {
    assert.match(
      renderLegalMarkdown("See https://example.com today"),
      /<a href="https:\/\/example\.com">https:\/\/example\.com<\/a>/
    );
  });
});

describe("formatLegalEdition", () => {
  it("formats the date in Moscow time per language", () => {
    assert.equal(
      formatLegalEdition("2026-12-01T22:30:00Z", 2, "en"),
      "Updated 2 December 2026 · version 2"
    );
    assert.equal(
      formatLegalEdition("2026-12-02T09:00:00Z", 1, "ru"),
      "Обновлено 2 декабря 2026 г. · версия 1"
    );
  });
});

describe("legalDescription", () => {
  it("takes the first paragraph as plain text", () => {
    assert.equal(
      legalDescription("Read [the rules](https://x.test) **now**.\n\nSecond."),
      "Read the rules now."
    );
  });

  it("shortens long text", () => {
    const text = legalDescription("word ".repeat(100), 20);
    assert.ok(text.length <= 20);
    assert.ok(text.endsWith("…"));
  });
});

it("renderLegalMarkdown does not load Markdown images", () => {
  const html = renderLegalMarkdown("![pixel](https://tracker.example/p.gif)");
  assert.ok(!html.includes("<img"), html);
});
