import { expect, test, type Page } from "@playwright/test";

async function signIn(
  page: Page,
  username = "admin",
  password = "local-test-password",
) {
  await page.goto("/");
  await page.getByLabel("Username", { exact: true }).fill(username);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

test("agent health follows the controller configuration and sign out is reachable", async ({
  page,
}, info) => {
  await signIn(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Agents", exact: true })
    .click();
  await expect(
    page
      .getByRole("row")
      .filter({ hasText: "Stale fixture agent" })
      .getByText("OFFLINE", { exact: true }),
  ).toBeVisible();
  await expect(
    page
      .getByRole("row")
      .filter({ hasText: "Browser fixture agent" })
      .getByText("ONLINE", { exact: true }),
  ).toBeVisible();
  await page.screenshot({
    path: info.outputPath("agents.png"),
    fullPage: true,
  });
  await page.getByRole("button", { name: "Sign out", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
  await page.reload();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
});

test("endpoint checks produce evidence and an actionable incident", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  await signIn(page);
  const navigation = page.getByRole("navigation");
  const name = `Browser ${info.project.name}`;
  await navigation
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await page.getByRole("button", { name: "Add endpoint", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Display name").fill(name);
  await dialog.getByLabel("Hostname or IP address").fill("127.0.0.1");
  await dialog
    .getByLabel("TCP port")
    .fill(process.env.NRA_BROWSER_TARGET_PORT!);
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(dialog).toBeHidden();
  const row = page.getByRole("row").filter({ hasText: name });
  await expect(row.getByText("UP", { exact: true })).toBeVisible();
  await row.getByRole("button", { name: "Evidence", exact: true }).click();
  await expect(dialog.getByText("SUCCESS", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Close dialog" }).click();

  await row.getByRole("button", { name: "Edit", exact: true }).click();
  await dialog
    .getByLabel("TCP port")
    .fill(process.env.NRA_BROWSER_CLOSED_PORT!);
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(row.getByText("DOWN", { exact: true })).toBeVisible();
  await navigation
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page.getByLabel("Search incidents").fill(name);
  await page
    .getByRole("button", { name: `${name}: DOWN`, exact: true })
    .click();
  await expect(
    dialog.getByText("CONNECTION REFUSED", { exact: true }),
  ).toBeVisible();
  await dialog
    .getByLabel("Note", { exact: true })
    .fill("Investigated through the browser");
  await dialog
    .getByRole("button", { name: "Acknowledge", exact: true })
    .click();
  await expect(dialog.getByText("ACKNOWLEDGED", { exact: true })).toBeVisible();
  await expect(
    dialog.getByText("Investigated through the browser", { exact: true }),
  ).toBeVisible();
  page.once("dialog", (confirmation) => confirmation.accept());
  await dialog.getByRole("button", { name: "Resolve", exact: true }).click();
  await expect(dialog.getByText("RESOLVED", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Close dialog" }).click();

  await navigation
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await row.getByRole("checkbox", { name: `Select ${name}` }).check();
  page.once("dialog", (confirmation) => confirmation.accept());
  await page.getByRole("button", { name: "delete", exact: true }).click();
  await expect(row).toHaveCount(0);
});

test("invalid imports show validation errors before applying", async ({
  page,
}) => {
  await signIn(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await page.getByRole("button", { name: "Bulk import", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Or paste content").fill("example.com:70000");
  await dialog.getByRole("button", { name: "Validate and preview" }).click();
  await expect(dialog.getByText(/Row 1:/)).toBeVisible();
  await expect(
    dialog.getByRole("button", { name: "Import validated endpoints" }),
  ).toBeDisabled();
});

test("a viewer sees monitoring data without inventory write controls", async ({
  page,
}) => {
  await signIn(page, "browser-viewer", "incorrect-password");
  await expect(page.getByRole("alert")).toBeVisible();
  await page
    .getByLabel("Password", { exact: true })
    .fill("viewer-test-password");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { level: 1, name: "Endpoints" }),
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "Add endpoint" })).toHaveCount(
    0,
  );
  await expect(page.getByRole("button", { name: "Bulk import" })).toHaveCount(
    0,
  );
});
