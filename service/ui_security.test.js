import test from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import vm from "node:vm";

function loadCore() {
  const code = readFileSync(new URL("../internal/addon/ui/core.js", import.meta.url), "utf8");
  const ctx = {
    window: {
      addEventListener: () => {},
      parent: { postMessage: () => {} },
    },
    document: {
      addEventListener: () => {},
      getElementById: () => null,
    },
    URL,
    Map,
    Set,
    setTimeout,
    clearTimeout,
  };
  vm.runInNewContext(code, ctx);
  return ctx.window.K;
}

test("renderMarkdown escapes XSS payloads and blocks javascript: links", () => {
  const K = loadCore();

  const xss1 = K.renderMarkdown('<script>alert(1)</script> **bold** __under__ *ital* ~~strike~~ ||secret||');
  assert.ok(!xss1.includes("<script>"));
  assert.ok(xss1.includes("&lt;script&gt;"));
  assert.ok(xss1.includes("<b>bold</b>"));
  assert.ok(xss1.includes("<u>under</u>"));
  assert.ok(xss1.includes("<i>ital</i>"));
  assert.ok(xss1.includes("<s>strike</s>"));
  assert.ok(xss1.includes('class="tg-spoiler"'));

  const jsLink = K.renderMarkdown('[click](javascript:alert(1))');
  assert.ok(!jsLink.includes("<a "), "javascript: links must not render as anchors");

  const attrBreak = K.renderMarkdown('[ok](https://example.com/"onmouseover="alert(1))');
  assert.ok(!attrBreak.includes('"onmouseover='), "quotes in URL must stay escaped");

  const safeLink = K.renderMarkdown('[docs](https://example.com/help)');
  assert.ok(safeLink.includes('<a href="https://example.com/help"'));

  const quote = K.renderMarkdown('> line 1\n> **line 2**');
  assert.ok(quote.includes("<blockquote>line 1\n<b>line 2</b></blockquote>"));

  // Multiple links + underscore variables must never break target="_blank" or href attributes.
  const twoLinks = K.renderMarkdown('[One](https://a.example) and [Two](https://b.example) {first_name}', { first_name: "Аня" });
  assert.equal((twoLinks.match(/target="_blank" rel="noopener noreferrer"/g) || []).length, 2);
  assert.ok(!twoLinks.includes("<i>blank"), "underscore regex must not corrupt target=_blank");
  assert.ok(twoLinks.includes("Аня"));

  // {var} inside href must not inject <span class="var-hl"> markup inside href attribute.
  const varHref = K.renderMarkdown('[Open](https://example.com/{tg_id})');
  assert.ok(varHref.includes('<a href="https://example.com/{tg_id}" target="_blank" rel="noopener noreferrer">Open</a>'), varHref);

  // Backslash-escaped formatting stays literal and prototype keys are ignored.
  const esc = K.renderMarkdown('\\*literal\\* {constructor}', {});
  assert.ok(!esc.includes("<i>literal</i>"));
  assert.ok(esc.includes("*literal*"));
  assert.ok(esc.includes('<span class="var-hl">{constructor}</span>'));

  // Inline Telegram Premium custom emoji syntax renders safely (both ![👍](tg://emoji?id=...) and [👍](tg://emoji?id=...)) and rejects non-numeric IDs.
  const prem = K.renderMarkdown('[📱](tg://emoji?id=5399978620808638859)');
  assert.ok(prem.includes('class="tg-custom-emoji"') && prem.includes('5399978620808638859'));
  const premBang = K.renderMarkdown('![🔥](tg://emoji?id=5397694634510037843)');
  assert.ok(premBang.includes('class="tg-custom-emoji"') && premBang.includes('5397694634510037843') && !premBang.includes('!<span'));
  const badPrem = K.renderMarkdown('[📱](tg://emoji?id="onload=alert(1))');
  assert.ok(!badPrem.includes('class="tg-custom-emoji"'));
  assert.ok(!badPrem.includes('"onload='));

  // C47: Backticked {var} or tg://emoji inside href must not break out of href attribute or strip target/rel.
  const tokenBreak = K.renderMarkdown('[Click](https://example.com/`{foo}`)');
  assert.ok(!tokenBreak.includes('<a href="https://example.com/<code>'), tokenBreak);
  const emojiBreak = K.renderMarkdown('[Click](https://example.com/[🔥](tg://emoji?id=5397694634510037843))');
  assert.ok(!emojiBreak.includes('<a href="https://example.com/<span'), emojiBreak);
});

test("every $(" + '"id"' + ") referenced in UI scripts exists in index.html", () => {
  const html = readFileSync(new URL("../internal/addon/ui/index.html", import.meta.url), "utf8");
  const htmlIds = new Set([...html.matchAll(/\bid="([^"]+)"/g)].map((m) => m[1]));
  const scripts = ["core.js", "menu.js", "growth.js", "notify.js", "broadcast.js", "look.js", "settings.js"];
  const missing = [];
  for (const name of scripts) {
    const src = readFileSync(new URL("../internal/addon/ui/" + name, import.meta.url), "utf8");
    for (const m of src.matchAll(/\$\("([^"]+)"\)/g)) {
      if (!htmlIds.has(m[1])) {
        missing.push(`${name}: #${m[1]}`);
      }
    }
  }
  assert.deepEqual(missing, [], "Missing DOM IDs in index.html: " + missing.join(", "));
});

test("UI scripts contain no unsafe innerHTML assignments outside renderMarkdown", () => {
  const scripts = ["core.js", "menu.js", "growth.js", "notify.js", "broadcast.js", "look.js", "settings.js"];
  for (const name of scripts) {
    const src = readFileSync(new URL("../internal/addon/ui/" + name, import.meta.url), "utf8");
    const matches = [...src.matchAll(/\.innerHTML\s*=/g)];
    if (name === "core.js") {
      assert.equal(matches.length, 1, "core.js should only assign innerHTML once for sanitized renderMarkdown");
    } else {
      assert.equal(matches.length, 0, `${name} must not use innerHTML`);
    }
  }
});

test("UI contains no HTML <form> or submit buttons (Mikan iframe sandbox omits allow-forms)", () => {
  const html = readFileSync(new URL("../internal/addon/ui/index.html", import.meta.url), "utf8");
  assert.ok(!/<form\b/i.test(html), "index.html must not contain <form> tags");
  assert.ok(!/type\s*=\s*["']submit["']/i.test(html), "index.html must not contain submit buttons");
  const scripts = ["core.js", "menu.js", "growth.js", "notify.js", "broadcast.js", "look.js", "settings.js"];
  for (const name of scripts) {
    const src = readFileSync(new URL("../internal/addon/ui/" + name, import.meta.url), "utf8");
    assert.ok(!/\.onsubmit\b/.test(src), `${name} must not rely on onsubmit inside sandboxed iframe`);
  }
});

test("style.css enforces [hidden] { display: none !important } so flex/grid never leak hidden elements", () => {
  const css = readFileSync(new URL("../internal/addon/ui/style.css", import.meta.url), "utf8");
  assert.match(css, /\[hidden\]\s*\{\s*display\s*:\s*none\s*!important\s*;?\s*\}/);
});

test("fonts.css has zero data: URLs and references existing self-hosted font files (Mikan v3 CSP font-src 'self')", () => {
  const css = readFileSync(new URL("../internal/addon/ui/fonts.css", import.meta.url), "utf8");
  assert.ok(!/data:font\//i.test(css), "fonts.css must not inline data:font/ URLs under Mikan v3 CSP");
  const urls = [...css.matchAll(/url\(["']?([^)"']+)["']?\)/g)].map((m) => m[1]);
  assert.ok(urls.length >= 4, "expected self-hosted font URLs in fonts.css");
  for (const rel of urls) {
    assert.ok(!rel.startsWith("http") && !rel.startsWith("data:"), "font URL must be relative: " + rel);
    const full = new URL("../internal/addon/ui/" + rel, import.meta.url);
    assert.ok(existsSync(full), "missing font asset referenced by fonts.css: " + rel);
  }
});

test("core.js supports Mikan v3 MessageChannel bridge RPC", async () => {
  const code = readFileSync(new URL("../internal/addon/ui/core.js", import.meta.url), "utf8");
  let winHandler = null;
  const parentObj = { postMessage: () => {} };
  const ctx = {
    window: {
      addEventListener: (ev, fn) => { if (ev === "message") winHandler = fn; },
      parent: parentObj,
    },
    document: {
      addEventListener: () => {},
      getElementById: () => null,
    },
    URL, Map, Set, setTimeout, clearTimeout,
  };
  vm.runInNewContext(code, ctx);
  const K = ctx.window.K;

  // Simulate Mikan v3 host sending a MessagePort on init and replying with real rpc.result.
  const sent = [];
  const fakePort = {
    onmessage: null,
    start: () => {},
    postMessage: (msg) => {
      sent.push(msg);
      if (msg.type === "rpc") {
        fakePort.onmessage({ data: { type: "rpc.result", id: msg.id, ok: true, result: { pong: 1 } } });
      }
    },
  };
  winHandler({ source: parentObj, data: { type: "init", bridge: 3, caps: ["rpc", "download"] }, ports: [fakePort] });

  const r = await K.rpc("GET", "/status");
  assert.equal(r.status, 200);
  assert.deepEqual(r.body, { pong: 1 });
  assert.equal(sent.length, 1);
  assert.equal(typeof sent[0].id, "number");
  assert.equal(sent[0].method, "http");
  assert.equal(sent[0].params.method, "GET");
  assert.equal(sent[0].params.path, "/status");
  assert.ok(sent[0].deadline_ms >= 300 && sent[0].deadline_ms <= 15000);
});

test("core.js treats explicit empty caps: [] as disabled and ignores non-init ports (C48)", () => {
  const code = readFileSync(new URL("../internal/addon/ui/core.js", import.meta.url), "utf8");
  let winHandler = null;
  const parentObj = { postMessage: () => { throw new Error("must not fallback to wildcard window.parent.postMessage"); } };
  const ctx = {
    window: {
      addEventListener: (ev, fn) => { if (ev === "message") winHandler = fn; },
      parent: parentObj,
    },
    document: {
      addEventListener: () => {},
      getElementById: () => null,
    },
    URL, Map, Set, setTimeout, clearTimeout,
  };
  vm.runInNewContext(code, ctx);
  const K = ctx.window.K;

  const fakePort = { onmessage: null, start: () => {}, postMessage: () => {} };
  // Non-init message carrying a port must be ignored.
  winHandler({ source: parentObj, data: { type: "other" }, ports: [fakePort] });
  assert.equal(K.hasBridge(), false);

  // Explicit empty caps: [] must NOT be treated as all capabilities enabled.
  winHandler({ source: parentObj, data: { type: "init", bridge: 3, caps: [] }, ports: [fakePort] });
  assert.equal(K.hasBridge(), true);
  assert.equal(K.hasBridgeCap("download"), false);
  assert.equal(K.hasBridgeCap("copy"), false);
});
