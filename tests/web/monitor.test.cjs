// npm install --prefix tests/web --no-save playwright
// node --test tests/web/monitor.test.cjs  (Chrome, or PLAYWRIGHT_CHANNEL=chromium)
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");
const catalog = require("../../seed/sites.json");

const clock = new Date("2026-12-29T22:30:00Z");
const ago = (minutes = 0) => new Date(+clock - minutes * 60000).toISOString();
function mockStatus() {
  const sites = catalog.map(({ slug, name, group }, i) => {
    const down = i % 6 === 3;
    const code = down ? i % 4 === 3 ? 404 : 0 : 200;
    const points = Array.from({ length: 46 }, (_, j) =>
      [clock / 1000 - 1800 * (45 - j), 250 + i + Math.sin(j * (0.3 + i + 1)) * 50 + (j % 11 === (i + 1) % 11 ? 90 : 0), j % 8 ? 100 : 99]);
    const windows = Object.fromEntries(["day", "week", "month", "year", "all"].map((key, index) =>
      [key, { uptime: down ? 95.6 : 100, responseTime: 273 + index, points }]));
    return { slug, name, group, nodeAlias: i % 8 === 1 ? "" : "nodo-0" + (1 + i % 5), responseTime: 213 + i,
      status: down ? "down" : "up", httpCode: code, checkedAt: ago(), downSince: down ? ago(42) : null, windows };
  });
  const events = sites.slice(0, 13).map(({ slug, name }, i) => ({
    slug, name, status: i % 3 === 0 ? "up" : "down", at: ago(i * 46), durationSeconds: 882, httpCode: 502,
  }));
  Object.assign(events.at(-1), { slug: "portal-retirado", name: "Portal retirado" });
  return { status: "partial_outage", sites, events, updatedAt: ago(), mode: "pilot", catalogStale: false };
}

test("estado, filtros, gráficas, cronología y disponibilidad del monitor", async t => {
  const browser = await chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "chrome" });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1360, height: 880 }, colorScheme: "light" });
  page.setDefaultTimeout(4000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.clock.install({ time: clock });
  await page.addInitScript(() => {
    window.copied = [];
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async text => { window.copied.push(text); } },
    });
  });
  let data = mockStatus();
  let requests = 0;
  await page.route("**/*", route => {
    const { pathname, host } = new URL(route.request().url());
    if (host !== "monitor.test") return route.abort();
    if (pathname === "/status.json") {
      requests++;
      return route.fulfill(data ? { json: data } : { status: 503 });
    }
    return route.fulfill({ path: join(__dirname, "../../web", pathname === "/" ? "index.html" : pathname) });
  });
  const screenshot = async name => {
    if (process.env.WEB_SCREENSHOTS) await page.screenshot({ path: join(process.env.WEB_SCREENSHOTS, name + ".png") });
  };
  const commands = page.locator("dialog details#site-commands");
  const checkCommands = async slug => {
    assert.equal(await page.locator("dialog code#site-slug").textContent(), slug);
    assert.equal(await commands.evaluate(el => el.open), false);
    await page.getByRole("button", { name: "Copiar identificador", exact: true }).click();
    assert.equal(await page.evaluate(() => window.copied.at(-1)), slug);
    assert.equal(await page.locator("#copy-slug [role=status]").textContent(), "Copiado");
    const summary = commands.locator("summary");
    assert.match(await summary.innerText(), /Comandos de terminal/);
    await summary.click();
    assert.equal(await commands.evaluate(el => el.open), true);
    assert.doesNotMatch(await commands.textContent(), /AWS_PROFILE/);
    const lines = commands.locator(".command");
    const texts = await lines.locator("code").allTextContents();
    for (const action of ["disable", "enable"]) assert.ok(texts.includes("./monitor sites " + action + " " + slug));
    assert.ok(texts.includes("./monitor sites update " + slug + " --timeout-seconds 30 --max-attempts 3"));
    for (const [index, text] of texts.entries()) {
      await lines.nth(index).locator("button").click();
      assert.equal(await page.evaluate(() => window.copied.at(-1)), text);
      assert.equal(await page.locator(".copy-feedback:not(:empty)").count(), 1);
    }
    await commands.evaluate(el => el.scrollIntoView({ block: "center" }));
  };
  await page.goto("https://monitor.test");
  await page.locator("#results").waitFor();
  await page.evaluate(() => document.fonts.ready);
  assert.equal(await page.locator("#total").textContent(), "50");
  assert.equal(await page.locator(".group-title").count(), 6);
  assert.match(await page.locator("#updated").innerText(), /16:30 CDMX/);
  await screenshot("desktop");
  await page.click("#collapse");
  assert.equal(await page.locator(".row:visible").count(), 0);
  await page.locator(".group-title").first().click();
  assert.equal(await page.locator(".row:visible").count(), 9);
  await page.fill("#query", "titulacion");
  assert.equal(await page.locator(".row").count(), 1);
  await page.selectOption("#status", "down");
  await page.selectOption("#group", "UPA");
  await page.locator(".alias").click();
  assert.equal(await page.locator("#node").inputValue(), "nodo-04");
  await page.click(".name");
  assert.equal(await page.locator("dialog[open] h2").textContent(), "UPA TITULACIÓN");
  await page.click('[data-window="month"]');
  assert.match(await page.locator(".legend").first().textContent(), /275 ms/);
  await screenshot("detail");
  await checkCommands("upa-titulacion");
  await screenshot("commands-desktop");
  data.updatedAt = new Date(+clock + 60000).toISOString();
  data.sites.find(site => site.slug === "upa-titulacion").httpCode = 502;
  await page.clock.fastForward(60000);
  await page.locator("#site-code").filter({ hasText: "HTTP 502" }).waitFor();
  assert.equal(await commands.evaluate(el => el.open), true);
  await page.keyboard.press("Escape");
  await page.click("#clear");
  await page.fill("#query", "upa-campus-digital-santander");
  assert.equal(await page.locator(".row").count(), 1);
  assert.equal(await page.locator(".name").getAttribute("data-site"), "upa-campus-digital-santander");
  await page.click("#clear");
  await page.click("#theme");
  assert.equal(await page.locator("html").getAttribute("data-theme"), "dark");
  await screenshot("dark");
  await page.locator('.name[data-site="v2-ieec"]').click();
  await commands.locator("summary").press("Enter");
  await screenshot("commands-dark");
  await page.keyboard.press("Escape");
  await page.click("#theme");
  for (const width of [1152, 1024, 941, 768, 735, 390, 320]) {
    await page.setViewportSize({ width, height: 854 });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "desbordamiento en " + width);
    if (width === 390 || width === 320) await screenshot("mobile-" + width);
  }
  await page.locator('.name[data-site="upa-campus-digital-santander"]').click();
  await checkCommands("upa-campus-digital-santander");
  assert.doesNotMatch(await commands.textContent(), /upa-titulacion/);
  assert.ok(await page.locator("dialog[open]").evaluate(el => el.scrollWidth <= el.clientWidth));
  assert.ok(await commands.evaluate(el => el.scrollWidth <= el.clientWidth));
  await screenshot("commands-mobile-320");
  await page.keyboard.press("Escape");
  await page.click('[data-view="timeline"]');
  await page.click("#more");
  assert.equal(await page.locator(".event").count(), 13);
  assert.match(await page.locator(".event").first().innerText(), /14 min/);
  await page.locator(".event button").first().click();
  assert.equal(await page.locator("#site-name").textContent(), "UPA");
  await page.click("#dismiss");
  await page.getByRole("button", { name: "Portal retirado" }).click();
  await checkCommands("portal-retirado");
  assert.equal(await commands.locator("code").first().textContent(), "./monitor sites enable portal-retirado");
  assert.equal(await page.locator(".periods").isVisible(), false);
  assert.equal(await page.locator("#charts").isVisible(), false);
  await page.evaluate(() => { navigator.clipboard.writeText = async () => { throw new Error("denegado"); }; });
  await page.click("#copy-slug");
  assert.equal(await page.evaluate(() => getSelection().toString()), "portal-retirado");
  assert.match(await page.locator("#copy-slug [role=status]").innerText(), /texto seleccionado/);
  await page.click("#dismiss");
  const before = requests;
  data = null;
  await page.clock.fastForward(660000);
  await page.waitForFunction(() => document.querySelector("#notice").textContent.includes("última consulta"));
  assert.ok(requests > before);
  assert.match(await page.locator("#notice").textContent(), /desactualizados/);
  assert.equal(await page.locator("#total").textContent(), "50");
  data = { sites: [], events: [], status: "no_data", updatedAt: new Date(+clock + 660000).toISOString() };
  await page.click("#reload");
  await page.getByRole("heading", { name: "Sin servicios activos" }).waitFor();
  assert.deepEqual(errors, []);
});
