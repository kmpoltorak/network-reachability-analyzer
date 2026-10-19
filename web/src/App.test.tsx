import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { App } from "./App";
import { ConfigForm } from "./components";

afterEach(() => vi.unstubAllGlobals());

test("operator signs in and sees real API endpoint data", async () => {
  let authenticated = false;
  const requests: { path: string; init: RequestInit }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init: RequestInit) => {
      requests.push({ path, init });
      let data: unknown = { items: [], total: 0, limit: 50, offset: 0 };
      let status = 200;
      if (path.endsWith("/auth/me")) {
        data = { error: { message: "login required" } };
        status = 401;
      }
      if (path.endsWith("/auth/login")) {
        authenticated = true;
        data = {
          operator: { username: "operator", role: "operator" },
          csrf_token: "csrf-for-test",
        };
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
  render(<App />);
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
  fireEvent.click(screen.getByRole("button", { name: "Endpoints" }));
  await screen.findByText("Example service");
  expect(screen.getByText("fresh observations disagree").textContent).toContain(
    "disagree",
  );
  const login = requests.find((r) => r.path.endsWith("/auth/login"));
  expect(JSON.parse(String(login?.init.body))).toEqual({
    username: "operator",
    password: "test-password",
  });
  expect(
    requests.find((r) => r.path.includes("/endpoints?"))?.init.headers,
  ).toMatchObject({ "X-CSRF-Token": "csrf-for-test" });
});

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
