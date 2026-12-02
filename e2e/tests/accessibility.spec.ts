import { test, expect } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

// Automated accessibility check (axe-core: WCAG 2.1 A/AA and best-practice rules) on every
// public page. It only reads pages, so it also runs against production.
// axe finds roughly a third of WCAG problems; keyboard use and screen-reader
// wording still need a manual check.
const pages = [
  "/",
  "/?q=sqlite",
  "/about",
  "/login",
  "/register",
  "/weather",
];

for (const path of pages) {
  test(`${path} has no axe violations @readonly`, async ({ page }) => {
    await page.goto(path);
    const results = await new AxeBuilder({ page })
      .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "best-practice"])
      .analyze();
    const summary = results.violations.map(
      (v) => `${v.id} (${v.impact}): ${v.help} [${v.nodes.length}x] ${v.nodes.map((n) => n.target.join(" ")).slice(0, 3).join(", ")}`,
    );
    expect(summary).toEqual([]);
  });
}
