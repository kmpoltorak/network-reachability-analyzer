import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { App } from "./App";
import { ConfigForm } from "./components";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  delete document.documentElement.dataset.theme;
});

test.each(["default", "invalid", "blocked"])(
  "operator sees endpoint data and keeps usable display preferences with %s storage",
  async (storage) => {
    if (storage === "invalid")
      localStorage.setItem("nra.refreshSeconds", "invalid");
    if (storage === "invalid") localStorage.setItem("nra.theme", "invalid");
    if (storage === "blocked") {
      for (const method of ["getItem", "setItem"] as const) {
        vi.spyOn(Storage.prototype, method).mockImplementation(() => {
          throw new DOMException("Storage disabled", "SecurityError");
        });
      }
    }
    let authenticated = false;
    const session = {
      operator: { username: "operator", role: "operator" },
      csrf_token: "csrf-for-test",
    };
    const requests: { path: string; init: RequestInit }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (path: string, init: RequestInit) => {
        requests.push({ path, init });
        let data: unknown = { items: [], total: 0, limit: 50, offset: 0 };
        let status = 200;
        if (path.endsWith("/auth/me")) {
          data = authenticated
            ? session
            : { error: { message: "login required" } };
          status = authenticated ? 200 : 401;
        }
        if (path.endsWith("/auth/login")) {
          authenticated = true;
          data = session;
        }
        if (path.includes("/endpoints?"))
          data = {
            items: [
              {
                id: "endpoint-1",
                host: "example.com",
                port: 443,
                name: "Example service",
                state: "PARTIAL",
                reason: "fresh observations disagree",
                enabled: true,
              },
            ],
            total: 1,
          };
        if (path.endsWith("/dashboard"))
          data = {
            states: { UP: 0, DOWN: 0, PARTIAL: 1, UNKNOWN: 0 },
            counters: {},
            samples: [],
            regions: [],
            agents_online: 2,
            agents_total: 2,
            capacity: 4,
            backlog: 0,
            leased: 0,
            overdue: 0,
            active_incidents: 1,
            pending_alerts: 0,
            failed_alerts: 0,
            oldest_pending_seconds: 0,
          };
        return new Response(JSON.stringify(data), {
          status,
          headers: { "Content-Type": "application/json" },
        });
      }),
    );
    const view = render(<App />);
    await screen.findByRole("button", { name: "Sign in" });
    fireEvent.change(screen.getByLabelText("Username"), {
      target: { value: "operator" },
    });
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "test-password" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    await screen.findByRole("navigation");
    expect(authenticated).toBe(true);
    expect(screen.queryByRole("button", { name: /^Refresh$/ })).toBeNull();
    const interval = screen.getByLabelText("Auto-refresh", {
      exact: true,
    }) as HTMLSelectElement;
    expect(
      screen.queryByRole("button", { name: "Help for Auto-refresh" }),
    ).toBeNull();
    expect(interval.value).toBe("10");
    const theme = screen.getByLabelText("Theme", {
      exact: true,
    }) as HTMLSelectElement;
    expect(theme.value).toBe("system");
    expect(document.documentElement.dataset.theme).toBe("system");
    expect(screen.queryByRole("button", { name: "Help for Theme" })).toBeNull();
    fireEvent.change(theme, { target: { value: "dark" } });
    expect(document.documentElement.dataset.theme).toBe("dark");
    if (storage !== "blocked")
      expect(localStorage.getItem("nra.theme")).toBe("dark");
    fireEvent.change(interval, { target: { value: "30" } });
    expect(interval.value).toBe("30");
    if (storage !== "blocked")
      expect(localStorage.getItem("nra.refreshSeconds")).toBe("30");
    fireEvent.click(screen.getByRole("button", { name: "Endpoints" }));
    await screen.findByText("Example service");
    expect(
      screen.getByText("fresh observations disagree").textContent,
    ).toContain("disagree");
    const login = requests.find((r) => r.path.endsWith("/auth/login"));
    expect(JSON.parse(String(login?.init.body))).toEqual({
      username: "operator",
      password: "test-password",
    });
    expect(
      requests.find((r) => r.path.includes("/endpoints?"))?.init.headers,
    ).toMatchObject({ "X-CSRF-Token": "csrf-for-test" });
    fireEvent.change(screen.getByLabelText("Search endpoints"), {
      target: { value: "Example" },
    });
    fireEvent.change(interval, { target: { value: "0" } });
    expect(
      (screen.getByLabelText("Search endpoints") as HTMLInputElement).value,
    ).toBe("Example");
    view.unmount();
    render(<App />);
    await screen.findByRole("navigation");
    expect(
      (
        screen.getByLabelText("Auto-refresh", {
          exact: true,
        }) as HTMLSelectElement
      ).value,
    ).toBe(storage === "blocked" ? "10" : "0");
    expect(
      (screen.getByLabelText("Theme", { exact: true }) as HTMLSelectElement)
        .value,
    ).toBe(storage === "blocked" ? "system" : "dark");
    expect(document.documentElement.dataset.theme).toBe(
      storage === "blocked" ? "system" : "dark",
    );
  },
);

test("invalid structured configuration is shown to the operator and not submitted", async () => {
  const save = vi.fn();
  render(
    <ConfigForm
      fields={[
        {
          key: "labels",
          label: "Agent labels",
          help: "Label key/value pairs used by policy selectors.",
          type: "json",
        },
      ]}
      initial={{ labels: {} }}
      save={save}
    />,
  );
  fireEvent.change(screen.getByLabelText("Agent labels"), {
    target: { value: "{ broken" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByRole("alert");
  expect(save).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("Agent labels"), {
    target: { value: '{"network":"example"}' },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith({ labels: { network: "example" } }),
  );
});
