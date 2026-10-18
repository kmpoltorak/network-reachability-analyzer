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
  await expect(
    dialog.getByRole("button", { name: "Delete incident" }),
  ).toHaveCount(0);
  await expect(dialog.locator(".timeline-event p")).toHaveText([
    "POSSIBLE ENDPOINT FAILURE",
  ]);
  await dialog
    .getByLabel("Note", { exact: true })
    .fill("Investigated_through_the_browser");
  await dialog
    .getByRole("button", { name: "Acknowledge", exact: true })
    .click();
  await expect(dialog.getByText("ACKNOWLEDGED", { exact: true })).toBeVisible();
  await expect(
    dialog.getByText("Investigated_through_the_browser", { exact: true }),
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

  // Remove the monitored target first so ongoing failures cannot immediately
  // create a new incident while testing permanent history deletion.
  await navigation
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page.getByLabel("Search incidents").fill(name);
  const incidentButton = page.getByRole("button", {
    name: `${name}: DOWN`,
    exact: true,
  });
  await incidentButton.click();
  await expect(
    dialog.getByRole("button", { name: "Delete incident", exact: true }),
  ).toBeVisible();
  page.once("dialog", (confirmation) => confirmation.dismiss());
  await dialog
    .getByRole("button", { name: "Delete incident", exact: true })
    .click();
  await expect(dialog).toBeVisible();
  page.once("dialog", (confirmation) => confirmation.accept());
  await dialog
    .getByRole("button", { name: "Delete incident", exact: true })
    .click();
  await expect(dialog).toBeHidden();
  await expect(incidentButton).toHaveCount(0);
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
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page
    .getByRole("button", { name: "Resolved fixture incident", exact: true })
    .click();
  await expect(
    page.getByRole("dialog").getByRole("button", { name: "Delete incident" }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("dialog").getByRole("heading", { name: "Operator actions" }),
  ).toHaveCount(0);
});

test("operators can reopen resolved incidents but cannot delete them", async ({
  page,
}) => {
  await signIn(page, "browser-operator", "operator-test-password");
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page
    .getByRole("button", { name: "Resolved fixture incident", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByRole("button", { name: "Reopen", exact: true }),
  ).toBeVisible();
  await expect(
    dialog.getByRole("button", { name: "Delete incident" }),
  ).toHaveCount(0);
});

test("administrators can select and bulk delete resolved incidents", async ({
  page,
}, info) => {
  await signIn(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page.getByLabel("Search incidents").fill(`Bulk ${info.project.name}`);
  const selectAll = page.getByRole("checkbox", {
    name: "Select all resolved incidents on this page",
  });
  await selectAll.check();
  await expect(
    page.getByRole("button", { name: "Delete selected (2)", exact: true }),
  ).toBeEnabled();
  await page
    .getByRole("checkbox", {
      name: `Select Bulk ${info.project.name} one`,
      exact: true,
    })
    .uncheck();
  await expect(
    page.getByRole("button", { name: "Delete selected (1)", exact: true }),
  ).toBeEnabled();
  await selectAll.check();
  page.once("dialog", (confirmation) => confirmation.dismiss());
  await page
    .getByRole("button", { name: "Delete selected (2)", exact: true })
    .click();
  await expect(
    page.getByRole("button", {
      name: `Bulk ${info.project.name} one`,
      exact: true,
    }),
  ).toBeVisible();
  page.once("dialog", (confirmation) => confirmation.accept());
  await page
    .getByRole("button", { name: "Delete selected (2)", exact: true })
    .click();
  await expect(
    page.getByText("No matching incidents.", { exact: true }),
  ).toBeVisible();
  await expect(selectAll).toBeDisabled();
});
