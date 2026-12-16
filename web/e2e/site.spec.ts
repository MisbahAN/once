import { expect, type Page, test } from "@playwright/test";

test("landing replays a recorded run", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1 })).toContainText("exactly once");
  await expect(page.getByRole("heading", { name: /never wrote twice/i })).toBeVisible();
  const crash = page.getByRole("tabpanel", { name: "Kill the worker" });
  await crash.scrollIntoViewIfNeeded();
  await expect(crash.getByText("exited 137")).toBeVisible({ timeout: 20_000 });
});

test("the hero demo survives a killed worker", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Start the leak" }).click();
  await expect(page.locator(".log-line").first()).toBeVisible();
  await page.getByRole("button", { name: "Kill worker" }).click();
  await expect(page.getByText(/exited 137/)).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole("list", { name: "Outcome" })).toContainText("0 duplicate writes", { timeout: 60_000 });
});

async function start(page: Page, playbook: "rotate" | "fix") {
  await page.goto("/demo");
  if (playbook === "fix") await page.getByRole("button", { name: "Fix a broken build" }).click();
  await page.getByRole("button", { name: playbook === "rotate" ? "Start leak" : "Break the build" }).click();
  await expect(page.getByText(/· running/)).toBeVisible();
  // Arm chaos after the first worker has run, like a visitor reacting to the first event.
  await expect(page.locator(".log-line").first()).toBeVisible();
}

async function finish(page: Page) {
  await expect(page.getByText(/· done/)).toBeVisible({ timeout: 60_000 });
  await expect(page.getByRole("heading", { name: "Retro" })).toBeVisible();
  await expect(page.getByText("unsupported")).toHaveCount(0);
}

const world = (page: Page, key: string) => page.locator(".kv > div", { hasText: key });

test("rotation survives a killed worker and a late repo", async ({ page }) => {
  await start(page, "rotate");
  await page.getByRole("button", { name: "Kill worker" }).click();
  await page.getByRole("button", { name: "Add late repo" }).click();
  await expect(page.getByText(/exited 137/)).toBeVisible({ timeout: 20_000 });
  await finish(page);
  await expect(world(page, "active keys")).toContainText("1");
  await expect(world(page, "revoked keys")).toContainText("1");
  await expect(world(page, "mail sent")).toContainText("1");
  await expect(world(page, "duplicate writes")).toContainText("0");

  await page.getByRole("button", { name: "Run naive" }).click();
  await expect(page.locator(".naive .bad").first()).toBeVisible();
});

test("fix adapts to a renamed CI field", async ({ page }) => {
  await start(page, "fix");
  await page.getByRole("button", { name: "Rename field" }).click();
  await finish(page);
  await expect(world(page, "CI result field")).toContainText("conclusion");
  await expect(page.getByText(/model_mapping proposed/)).toBeVisible();
});

test("an action's proof shows each write once", async ({ page }) => {
  await start(page, "rotate");
  await finish(page);
  await page.getByRole("row", { name: /create_key/ }).first().click();
  await expect(page.getByText("Writes with this ID (1)")).toBeVisible();
});
