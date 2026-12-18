import { test } from "node:test";
import assert from "node:assert/strict";
import { parseFrontParts } from "../src/lib/frontparts.ts";

test("a non-array answer renders no components", () => {
  assert.deepEqual(parseFrontParts(null), []);
  assert.deepEqual(parseFrontParts({ component: "local.notice" }), []);
  assert.deepEqual(parseFrontParts("local.notice"), []);
});

test("unknown components and malformed entries are dropped", () => {
  const raw = [
    null,
    "local.notice",
    { component: "https://evil.example/x.js", title: "t", text: "x" },
    { component: "local.notice", title: 1, text: "x" },
    { component: "local.notice", title: "t" },
    { component: "local.notice", title: "  ", text: "x" },
    { component: "local.notice", title: "t", text: "x".repeat(501) },
    { component: "local.notice", title: "Заметка", text: "Текст" },
  ];
  assert.deepEqual(parseFrontParts(raw), [
    { component: "local.notice", title: "Заметка", text: "Текст" },
  ]);
});

test("a repeated component is shown once, the first one wins", () => {
  const raw = [
    { component: "local.notice", title: "Первая", text: "а" },
    { component: "local.notice", title: "Вторая", text: "б" },
  ];
  assert.deepEqual(parseFrontParts(raw), [
    { component: "local.notice", title: "Первая", text: "а" },
  ]);
});

test("output carries only the three typed fields, trimmed", () => {
  const raw = [
    {
      component: "local.notice",
      title: "  Заметка  ",
      text: "\nТекст\n",
      url: "https://tracking.example",
      status: "1",
      slug: "legacy",
    },
  ];
  const [part] = parseFrontParts(raw);
  assert.deepEqual(Object.keys(part).sort(), ["component", "text", "title"]);
  assert.equal(part.title, "Заметка");
  assert.equal(part.text, "Текст");
});

test("entries past the twentieth are ignored", () => {
  const filler = Array.from({ length: 20 }, () => ({
    component: "other.key",
    title: "t",
    text: "x",
  }));
  const late = { component: "local.notice", title: "Поздняя", text: "x" };
  assert.deepEqual(parseFrontParts([...filler, late]), []);
});
