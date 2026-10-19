import { expect, test, type Page, type Response } from "@playwright/test";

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

function approveBulkDeletion(page: Page, text: string | null = "DELETE") {
  page.once("dialog", async (confirmation) => {
    page.once("dialog", (entry) =>
      text === null ? entry.dismiss() : entry.accept(text),
    );
    await confirmation.accept();
  });
}

test("configuration fields provide accessible help and preserve controller and AI settings", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  await signIn(page);
  const navigation = page.getByRole("navigation");
  const dialog = page.getByRole("dialog");
  const checkFields = async () => {
    const controls = dialog.locator("input, select, textarea");
    const count = await controls.count();
    expect(count).toBeGreaterThan(0);
    await expect(
      dialog.getByRole("button", { name: /^Help for / }),
    ).toHaveCount(count);
    for (const control of await controls.all()) {
      const description = await control.getAttribute("aria-describedby");
      expect(description).toBeTruthy();
      const text = await page.locator(`[id="${description}"]`).textContent();
      expect(text?.length).toBeGreaterThan(20);
    }
  };
  await navigation
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await page.getByRole("button", { name: "Add endpoint", exact: true }).click();
  await checkFields();
  const help = dialog.getByRole("button", {
    name: "Help for Hostname or IP address",
    exact: true,
  });
  const tip = dialog
    .getByRole("tooltip")
    .filter({ hasText: "Authorized DNS name" });
  if (info.project.name === "mobile") await help.tap();
  else await help.hover();
  await expect(tip).toBeVisible();
  await help.focus();
  await page.keyboard.press("Escape");
  await expect(tip).toBeHidden();
  await expect(dialog).toBeVisible();
  await help.press("Enter");
  await expect(tip).toBeVisible();
  await page.keyboard.press("Tab");
  await expect(tip).toBeHidden();
  await help.focus();
  await help.press("Enter");
  await expect(tip).toBeVisible();
  await dialog.getByLabel("Display name", { exact: true }).click();
  await expect(tip).toBeHidden();
  await dialog.getByRole("button", { name: "Close dialog" }).click();
  await page.getByRole("button", { name: "Bulk import", exact: true }).click();
  await checkFields();
  await dialog.getByLabel("Format", { exact: true }).selectOption("cartesian");
  await checkFields();
  await dialog.getByRole("button", { name: "Close dialog" }).click();

  for (const [view, button] of [
    ["Agents", "Provision agent"],
    ["Groups", "Create"],
    ["Policies", "Create"],
    ["Alert rules", "Create"],
    ["Destinations", "Create"],
    ["Maintenance", "Create"],
  ]) {
    await navigation.getByRole("button", { name: view, exact: true }).click();
    await page.getByRole("button", { name: button, exact: true }).click();
    await checkFields();
    await dialog.getByRole("button", { name: "Close dialog" }).click();
  }
  await navigation
    .getByRole("button", { name: "Settings", exact: true })
    .click();
  await page.getByRole("button", { name: "Add operator", exact: true }).click();
  await checkFields();
  await dialog.getByRole("button", { name: "Close dialog" }).click();
  await page
    .getByRole("button", { name: "Edit settings", exact: true })
    .click();
  await checkFields();
  const lastHelp = dialog.getByRole("button", {
    name: "Help for Redact AI evidence identities",
    exact: true,
  });
  await dialog.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  if (info.project.name === "mobile") await lastHelp.tap();
  else await lastHelp.hover();
  const lastTip = dialog
    .getByRole("tooltip")
    .filter({ hasText: "Replace identifying monitoring values" });
  await expect(lastTip).toBeVisible();
  const tipBounds = await lastTip.boundingBox();
  const modalBounds = await dialog.boundingBox();
  expect(tipBounds).not.toBeNull();
  expect(modalBounds).not.toBeNull();
  expect(tipBounds!.x).toBeGreaterThanOrEqual(modalBounds!.x);
  expect(tipBounds!.x + tipBounds!.width).toBeLessThanOrEqual(
    modalBounds!.x + modalBounds!.width,
  );
  expect(tipBounds!.y + tipBounds!.height).toBeLessThanOrEqual(
    modalBounds!.y + modalBounds!.height,
  );
  await page.screenshot({
    path: info.outputPath("configuration-help.png"),
    fullPage: true,
  });
  await page.keyboard.press("Escape");
  await expect(dialog).toBeVisible();
  await dialog
    .getByLabel("Maximum pending tasks", { exact: true })
    .fill("12000");
  await dialog
    .getByLabel("AI provider", { exact: true })
    .selectOption("ollama");
  await dialog
    .getByLabel("AI provider base URL", { exact: true })
    .fill("http://127.0.0.1:11434");
  await dialog.getByLabel("AI model", { exact: true }).fill("fixture-model");
  const costLimit = dialog.getByLabel("AI daily estimated cost limit", {
    exact: true,
  });
  await costLimit.fill("");
  await dialog
    .getByRole("button", { name: "Save for next restart", exact: true })
    .click();
  await expect(dialog).toBeVisible();
  expect(
    await costLimit.evaluate(
      (element) => (element as HTMLInputElement).validity.valueMissing,
    ),
  ).toBe(true);
  await costLimit.fill("1.25");
  await dialog
    .getByLabel("AI price per million input tokens", { exact: true })
    .fill("0.125");
  await dialog
    .getByLabel("Redact AI evidence identities", { exact: true })
    .uncheck();
  await dialog
    .getByRole("button", { name: "Save for next restart", exact: true })
    .click();
  await expect(dialog).toBeHidden();
  await expect(
    page.getByText(/Settings saved\. Restart every controller/),
  ).toBeVisible();
});

test("agent health, refresh preferences and sign out work without losing form drafts", async ({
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
  const interval = page.getByLabel("Auto-refresh", { exact: true });
  await expect(interval).toHaveValue("10");
  const agentRead = (response: Response) =>
    response.request().method() === "GET" &&
    response.url().includes("/api/v1/agents?");
  const firstRead = page.waitForResponse(agentRead);
  await interval.selectOption("5");
  await firstRead;
  await page.waitForResponse(agentRead, { timeout: 12000 });
  const offRead = page.waitForResponse(agentRead);
  await interval.selectOption("0");
  await offRead;
  await expect(
    page.waitForResponse(agentRead, { timeout: 6000 }),
  ).rejects.toThrow(/Timeout/);

  const navigation = page.getByRole("navigation");
  const waitForOverview = () =>
    Promise.all([
      page.waitForResponse((response) =>
        response.url().endsWith("/api/v1/dashboard"),
      ),
      page.waitForResponse((response) =>
        response.url().includes("/api/v1/incidents?"),
      ),
    ]);
  const overviewLoaded = waitForOverview();
  await navigation
    .getByRole("button", { name: "Overview", exact: true })
    .click();
  await overviewLoaded;
  await expect(page.getByText(/automatic refresh off/)).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Refresh", exact: true }),
  ).toHaveCount(0);
  const overviewRefreshed = waitForOverview();
  await interval.selectOption("5");
  await overviewRefreshed;
  await waitForOverview();
  const overviewStopped = waitForOverview();
  await interval.selectOption("0");
  await overviewStopped;

  await navigation
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  const filter = page.getByLabel("Search endpoints", { exact: true });
  const search = `Refresh draft ${info.project.name}`;
  const endpointRead = (response: Response) =>
    response.url().includes("/api/v1/endpoints?") &&
    new URL(response.url()).searchParams.get("search") === search;
  const filteredRead = page.waitForResponse(endpointRead);
  await filter.fill(search);
  await filteredRead;
  const initialRead = page.waitForResponse(endpointRead);
  await interval.selectOption("5");
  await initialRead;
  const periodicRead = page.waitForResponse(endpointRead, { timeout: 12000 });
  await page.getByRole("button", { name: "Add endpoint", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog
    .getByLabel("Display name", { exact: true })
    .fill("Unsaved endpoint");
  await periodicRead;
  await expect(dialog.getByLabel("Display name", { exact: true })).toHaveValue(
    "Unsaved endpoint",
  );
  await expect(filter).toHaveValue(search);
  await dialog.getByRole("button", { name: "Close dialog" }).click();
  await interval.selectOption("30");
  await page.reload();
  await expect(interval).toHaveValue("30");
  await expect(page.getByText(/refreshes every 30 seconds/)).toBeVisible();
  await page.screenshot({
    path: info.outputPath("refresh-preferences.png"),
    fullPage: true,
  });
  const theme = page.getByLabel("Theme", { exact: true });
  const root = page.locator("html");
  await expect(theme).toHaveValue("system");
  await expect(
    page.getByRole("button", { name: "Help for Auto-refresh" }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("button", { name: "Help for Theme" }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("img", { name: "Checks per second, minute average" }),
  ).toBeVisible();
  const appearance = () =>
    page.evaluate(() => {
      const style = (selector: string) =>
        getComputedStyle(document.querySelector(selector)!);
      return {
        page: style("html").backgroundColor,
        text: style("html").color,
        panel: style(".panel").backgroundColor,
        control: style("#dashboard-theme").backgroundColor,
        success: style(".status-up").backgroundColor,
        chart: style("polyline").stroke,
      };
    });
  await page.emulateMedia({ colorScheme: "light" });
  const light = await appearance();
  await page.emulateMedia({ colorScheme: "dark" });
  await expect.poll(async () => (await appearance()).page).not.toBe(light.page);
  const dark = await appearance();
  for (const key of Object.keys(light) as (keyof typeof light)[])
    expect(dark[key]).not.toBe(light[key]);
  await expect(theme).toHaveValue("system");
  await theme.selectOption("light");
  await expect(root).toHaveAttribute("data-theme", "light");
  await expect.poll(appearance).toEqual(light);
  await page.screenshot({
    path: info.outputPath("theme-light.png"),
    fullPage: true,
  });
  await theme.selectOption("dark");
  await page.emulateMedia({ colorScheme: "light" });
  await expect.poll(appearance).toEqual(dark);
  await page.screenshot({
    path: info.outputPath("theme-dark.png"),
    fullPage: true,
  });
  await page.reload();
  await expect(theme).toHaveValue("dark");
  await expect(
    page.getByRole("img", { name: "Checks per second, minute average" }),
  ).toBeVisible();
  await expect.poll(appearance).toEqual(dark);

  await theme.selectOption("system");
  await navigation
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await filter.fill(search);
  await page.getByRole("button", { name: "Add endpoint", exact: true }).click();
  await dialog.getByLabel("Display name", { exact: true }).fill("Theme draft");
  const lightDialog = await dialog.evaluate(
    (element) => getComputedStyle(element).backgroundColor,
  );
  await page.emulateMedia({ colorScheme: "dark" });
  await expect
    .poll(() =>
      dialog.evaluate((element) => getComputedStyle(element).backgroundColor),
    )
    .not.toBe(lightDialog);
  await expect(dialog.getByLabel("Display name", { exact: true })).toHaveValue(
    "Theme draft",
  );
  await expect(filter).toHaveValue(search);
  await expect(dialog).toHaveCSS("background-color", dark.panel);
  const fieldHelp = dialog.getByRole("button", {
    name: "Help for Hostname or IP address",
    exact: true,
  });
  if (info.project.name === "mobile") await fieldHelp.tap();
  else await fieldHelp.hover();
  await expect(
    dialog.getByRole("tooltip").filter({ hasText: "Authorized DNS name" }),
  ).toBeVisible();
  await page.screenshot({
    path: info.outputPath("theme-system-dialog.png"),
    fullPage: true,
  });
  await dialog.getByRole("button", { name: "Close dialog" }).click();
  await theme.selectOption("dark");
  await page.getByRole("button", { name: "Sign out", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
  await expect(page.locator(".login-card")).toHaveCSS(
    "background-color",
    dark.panel,
  );
  await page.reload();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
  await expect(root).toHaveAttribute("data-theme", "dark");
  await expect(page.locator(".login-card")).toHaveCSS(
    "background-color",
    dark.panel,
  );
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
  await dialog.getByLabel("Display name", { exact: true }).fill(name);
  await dialog
    .getByLabel("Hostname or IP address", { exact: true })
    .fill("127.0.0.1");
  await dialog
    .getByLabel("TCP port", { exact: true })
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
    .getByLabel("TCP port", { exact: true })
    .fill(process.env.NRA_BROWSER_CLOSED_PORT!);
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(row.getByText("DOWN", { exact: true })).toBeVisible();
  await navigation
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page.getByLabel("Search incidents", { exact: true }).fill(name);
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
  approveBulkDeletion(page);
  await page.getByRole("button", { name: "delete", exact: true }).click();
  await expect(row).toHaveCount(0);

  // Remove the monitored target first so ongoing failures cannot immediately
  // create a new incident while testing permanent history deletion.
  await navigation
    .getByRole("button", { name: "Incidents", exact: true })
    .click();
  await page.getByLabel("Search incidents", { exact: true }).fill(name);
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

test("import files support dropping, keyboard selection, replacement and validation errors", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  await signIn(page);
  await page.getByLabel("Theme", { exact: true }).selectOption("dark");
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  await page.getByRole("button", { name: "Bulk import", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const validate = dialog.getByRole("button", { name: "Validate and preview" });
  const apply = dialog.getByRole("button", {
    name: "Import validated endpoints",
  });
  const content = dialog.getByLabel("Or paste content", { exact: true });
  const input = dialog.getByLabel("Choose a file", { exact: true });
  const drop = async (
    id: string,
    files: { name: string; content: string }[],
  ) => {
    const transfer = await page.evaluateHandle((entries) => {
      const result = new DataTransfer();
      for (const entry of entries)
        result.items.add(
          new File([entry.content], entry.name, { type: "text/plain" }),
        );
      return result;
    }, files);
    try {
      const zone = dialog.locator(`#${id}`).locator("..");
      await zone.dispatchEvent("dragover", { dataTransfer: transfer });
      await expect(zone).toHaveClass(/dragging/);
      await zone.dispatchEvent("drop", { dataTransfer: transfer });
      await expect(zone).not.toHaveClass(/dragging/);
    } finally {
      await transfer.dispose();
    }
  };

  await content.fill("example.com:70000");
  await validate.click();
  await expect(dialog.getByText(/Row 1:/)).toBeVisible();
  await expect(apply).toBeDisabled();

  const chooserPromise = page.waitForEvent("filechooser");
  await input.focus();
  await input.press("Enter");
  const chooser = await chooserPromise;
  await chooser.setFiles({
    name: "targets.txt",
    mimeType: "text/plain",
    buffer: Buffer.from("192.0.2.10:443"),
  });
  await expect(content).toHaveValue("192.0.2.10:443");
  await expect(input.locator("..").getByRole("status")).toHaveText(
    "targets.txt",
  );
  await validate.click();
  await expect(apply).toBeEnabled();
  await page.screenshot({
    path: info.outputPath("import-file-drop.png"),
    fullPage: true,
  });

  // Delay a real preview response while the operator replaces its source file.
  let release!: () => void;
  let responseReady!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  const ready = new Promise<void>((resolve) => {
    responseReady = resolve;
  });
  await page.route("**/api/v1/import/preview", async (route) => {
    const response = await route.fetch();
    responseReady();
    await gate;
    await route.fulfill({ response });
  });
  try {
    await validate.click();
    await ready;
    await input.setInputFiles({
      name: "replacement.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("192.0.2.11:80"),
    });
    await expect(content).toHaveValue("192.0.2.11:80");
    release();
    await expect(validate).toBeEnabled();
    await expect(apply).toBeDisabled();
    await expect(dialog.getByRole("heading", { name: /new ·/ })).toHaveCount(0);
  } finally {
    release();
    await page.unroute("**/api/v1/import/preview");
  }
  await validate.click();
  await expect(apply).toBeEnabled();

  await input.setInputFiles({
    name: "large.txt",
    mimeType: "text/plain",
    buffer: Buffer.alloc(1048577),
  });
  await expect(dialog.getByRole("alert")).toHaveText("File exceeds 1 MiB");
  await expect(content).toHaveValue("");
  await expect(apply).toBeDisabled();
  await expect(dialog.getByRole("heading", { name: /new ·/ })).toHaveCount(0);
  await drop("import-file", [
    { name: "one.txt", content: "192.0.2.10:443" },
    { name: "two.txt", content: "192.0.2.11:443" },
  ]);
  await expect(dialog.getByRole("alert")).toHaveText(
    "Choose one file at a time",
  );
  await expect(apply).toBeDisabled();

  for (const [format, name, text] of [
    ["csv", "targets.csv", "host,port,name\n192.0.2.10,443,Example"],
    ["yaml", "targets.yaml", "endpoints:\n  - host: 192.0.2.10\n    port: 443"],
  ]) {
    await dialog.getByLabel("Format", { exact: true }).selectOption(format);
    await drop("import-file", [{ name, content: text }]);
    await expect(content).toHaveValue(text);
    await expect(dialog.getByRole("alert")).toHaveCount(0);
    await validate.click();
    await expect(
      dialog.getByRole("heading", { name: "1 new · 0 duplicates · 0 errors" }),
    ).toBeVisible();
    await expect(apply).toBeEnabled();
  }

  await dialog.getByLabel("Format", { exact: true }).selectOption("cartesian");
  for (const id of ["hosts-file", "ports-file"]) {
    await expect(
      dialog.locator(`#${id}`).locator("..").getByRole("status"),
    ).toHaveText("No file selected");
  }
  await drop("hosts-file", [
    { name: "hosts.txt", content: "192.0.2.10\n192.0.2.11" },
  ]);
  const portsChooserPromise = page.waitForEvent("filechooser");
  const portsInput = dialog.getByLabel("ports.txt", { exact: true });
  if (info.project.name === "mobile") await portsInput.tap();
  else await portsInput.click();
  await (
    await portsChooserPromise
  ).setFiles({
    name: "ports.txt",
    mimeType: "text/plain",
    buffer: Buffer.from("443"),
  });
  await expect(dialog.getByLabel("Hosts", { exact: true })).toHaveValue(
    "192.0.2.10\n192.0.2.11",
  );
  await expect(dialog.getByLabel("Ports", { exact: true })).toHaveValue("443");
  await validate.click();
  await expect(apply).toBeDisabled();
  await dialog
    .getByLabel("Create every host/port combination", { exact: true })
    .check();
  await validate.click();
  await expect(
    dialog.getByRole("heading", { name: "2 new · 0 duplicates · 0 errors" }),
  ).toBeVisible();
  await expect(apply).toBeEnabled();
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
  await page.getByLabel("Auto-refresh", { exact: true }).selectOption("0");
  await page.getByLabel("Theme", { exact: true }).selectOption("dark");
  await expect(page.getByLabel("Theme", { exact: true })).toHaveValue("dark");
  await expect(page.getByLabel("Auto-refresh", { exact: true })).toHaveValue(
    "0",
  );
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
  await page.getByLabel("Theme", { exact: true }).selectOption("dark");
  await expect(page.getByLabel("Theme", { exact: true })).toHaveValue("dark");
  await page.getByLabel("Auto-refresh", { exact: true }).selectOption("60");
  await expect(page.getByLabel("Auto-refresh", { exact: true })).toHaveValue(
    "60",
  );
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
  await page
    .getByLabel("Search incidents", { exact: true })
    .fill(`Bulk ${info.project.name}`);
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
  approveBulkDeletion(page, "incorrect");
  await page
    .getByRole("button", { name: "Delete selected (2)", exact: true })
    .click();
  await expect(
    page.getByRole("button", {
      name: `Bulk ${info.project.name} one`,
      exact: true,
    }),
  ).toBeVisible();
  approveBulkDeletion(page, null);
  await page
    .getByRole("button", { name: "Delete selected (2)", exact: true })
    .click();
  await expect(
    page.getByRole("button", {
      name: `Bulk ${info.project.name} one`,
      exact: true,
    }),
  ).toBeVisible();
  approveBulkDeletion(page);
  await page
    .getByRole("button", { name: "Delete selected (2)", exact: true })
    .click();
  await expect(
    page.getByText("No matching incidents.", { exact: true }),
  ).toBeVisible();
  await expect(selectAll).toBeDisabled();
});

test("configuration supports protected defaults, single deletion and confirmed bulk deletion", async ({
  page,
}, info) => {
  await signIn(page);
  const navigation = page.getByRole("navigation");
  await navigation
    .getByRole("button", { name: "Policies", exact: true })
    .click();
  await expect(
    page.getByRole("checkbox", { name: "Select Default", exact: true }),
  ).toBeDisabled();
  await expect(
    page.getByRole("checkbox", { name: "Select all entries on this page" }),
  ).toBeDisabled();
  await navigation.getByRole("button", { name: "Groups", exact: true }).click();
  const names = ["one", "two", "single"].map(
    (suffix) => `Bulk group ${info.project.name} ${suffix}`,
  );
  for (const name of names) {
    await page.getByRole("button", { name: "Create", exact: true }).click();
    await page
      .getByRole("dialog")
      .getByLabel("Group name", { exact: true })
      .fill(name);
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "Save", exact: true })
      .click();
    await expect(page.getByRole("dialog")).toBeHidden();
  }
  const single = page.locator(".entity-card").filter({ hasText: names[2] });
  page.once("dialog", (confirmation) => confirmation.accept());
  await single.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(single).toHaveCount(0);
  await page
    .getByRole("checkbox", { name: "Select all entries on this page" })
    .check();
  const remove = page.getByRole("button", {
    name: "Delete selected (2)",
    exact: true,
  });
  approveBulkDeletion(page, "incorrect");
  await remove.click();
  await expect(
    page.getByRole("heading", { name: names[0], exact: true }),
  ).toBeVisible();
  approveBulkDeletion(page, null);
  await remove.click();
  await expect(
    page.getByRole("heading", { name: names[1], exact: true }),
  ).toBeVisible();
  approveBulkDeletion(page);
  await remove.click();
  await expect(
    page.getByText("No configuration entries yet.", { exact: true }),
  ).toBeVisible();
});

test("endpoints support single deletion and page selection with an extra bulk confirmation", async ({
  page,
}, info) => {
  await signIn(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Endpoints", exact: true })
    .click();
  const names = ["single", "bulk"].map(
    (suffix) => `Deletion target ${info.project.name} ${suffix}`,
  );
  for (const [index, name] of names.entries()) {
    await page
      .getByRole("button", { name: "Add endpoint", exact: true })
      .click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Display name", { exact: true }).fill(name);
    await dialog
      .getByLabel("Hostname or IP address", { exact: true })
      .fill(index === 0 ? "127.0.0.1" : "::1");
    await dialog
      .getByLabel("TCP port", { exact: true })
      .fill(process.env.NRA_BROWSER_TARGET_PORT!);
    await dialog.getByRole("button", { name: "Save", exact: true }).click();
    await expect(dialog).toBeHidden();
  }
  const single = page.getByRole("row").filter({ hasText: names[0] });
  page.once("dialog", (confirmation) => confirmation.dismiss());
  await single.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(single).toBeVisible();
  page.once("dialog", (confirmation) => confirmation.accept());
  await single.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(single).toHaveCount(0);
  await page
    .getByRole("checkbox", { name: "Select all endpoints on this page" })
    .check();
  const bulk = page.getByRole("button", { name: "delete", exact: true });
  approveBulkDeletion(page, "incorrect");
  await bulk.click();
  await expect(
    page.getByRole("row").filter({ hasText: names[1] }),
  ).toBeVisible();
  approveBulkDeletion(page);
  await bulk.click();
  await expect(page.getByRole("row").filter({ hasText: names[1] })).toHaveCount(
    0,
  );
});
