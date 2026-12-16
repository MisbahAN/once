import { expect, type Page, test } from "@playwright/test";

test("landing explains and replays a real trace", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1 })).toContainText("exactly once");
  await expect(page.getByRole("heading", { name: "Numbers" })).toBeVisible();
  const crash = page.getByRole("figure", { name: /kill worker/ });
  await crash.scrollIntoViewIfNeeded();
  await expect(crash.getByText("exited 137")).toBeVisible({ timeout: 20_000 });
});

async function start(page: Page, playbook: "rotate" | "fix") {
  await page.goto("/demo");
  await page.getByLabel("Playbook").selectOption(playbook);
  await page.getByRole("button", { name: playbook === "rotate" ? "Start leak" : "Break the build" }).click();
  await expect(page.getByText(/· running/)).toBeVisible();
  // Arm chaos after the first worker has run, like a visitor reacting to the first event.
  await expect(page.locator(".terminal li").first()).toBeVisible();
}

async function finish(page: Page) {
  await expect(page.getByText(/· done/)).toBeVisible({ timeout: 60_000 });
  await expect(page.getByRole("heading", { name: "Retro" })).toBeVisible();
  await expect(page.getByText("unsupported")).toHaveCount(0);
}

test("rotation survives a killed worker and a late repo", async ({ page }) => {
  await start(page, "rotate");
  await page.getByRole("button", { name: "Kill worker" }).click();
  await page.getByRole("button", { name: "Add late repo" }).click();
  await expect(page.getByText(/exited 137/)).toBeVisible({ timeout: 20_000 });
  await finish(page);
  await expect(page.getByText("deploy-bot: 1 active key(s), 1 revoked")).toBeVisible();
  await expect(page.getByText("mail sent: 1")).toBeVisible();

  await page.getByRole("button", { name: "Run naive" }).click();
  await expect(page.getByRole("heading", { name: "Naive script, same chaos" })).toBeVisible();
  await expect(page.locator(".card .error").first()).toBeVisible();
});

test("fix adapts to a renamed CI field", async ({ page }) => {
  await start(page, "fix");
  await page.getByRole("button", { name: "Rename field" }).click();
  await finish(page);
  await expect(page.getByText("CI result field: conclusion")).toBeVisible();
  await expect(page.getByText(/model_mapping proposed/)).toBeVisible();
});

test("an action's proof shows each write once", async ({ page }) => {
  await start(page, "rotate");
  await finish(page);
  await page.getByRole("row", { name: /create_key/ }).first().click();
  await expect(page.getByText("Writes with this ID (1)")).toBeVisible();
});
