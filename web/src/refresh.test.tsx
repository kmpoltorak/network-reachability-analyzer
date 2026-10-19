import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { Feedback, RefreshIntervalContext, useResource } from "./components";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function Resource({ path, poll }: { path: string; poll: boolean }) {
  const resource = useResource<{ value: string }>(path, poll);
  return (
    <>
      <p>{resource.data?.value ?? "waiting"}</p>
      <Feedback error={resource.error} />
      <button onClick={resource.refresh}>Refresh data</button>
    </>
  );
}

function View({
  interval,
  path = "/fixture",
  poll = true,
}: {
  interval: number;
  path?: string;
  poll?: boolean;
}) {
  return (
    <RefreshIntervalContext.Provider value={interval}>
      <Resource path={path} poll={poll} />
    </RefreshIntervalContext.Provider>
  );
}

function response(value: string) {
  return new Response(JSON.stringify({ value }), {
    headers: { "Content-Type": "application/json" },
  });
}

async function tick(milliseconds = 0) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(milliseconds);
  });
}

test("polling follows the selected interval, off and explicit refresh without leaking timers", async () => {
  vi.useFakeTimers();
  let reads = 0;
  vi.stubGlobal("fetch", async () => response(`read ${++reads}`));
  const view = render(<View interval={10} />);
  await tick();
  expect(screen.getByText("read 1")).toBeTruthy();
  await tick(9999);
  expect(screen.getByText("read 1")).toBeTruthy();
  await tick(1);
  expect(screen.getByText("read 2")).toBeTruthy();
  view.rerender(<View interval={30} />);
  await tick();
  expect(screen.getByText("read 3")).toBeTruthy();
  await tick(29999);
  expect(screen.getByText("read 3")).toBeTruthy();
  await tick(1);
  expect(screen.getByText("read 4")).toBeTruthy();
  view.rerender(<View interval={0} />);
  await tick();
  expect(screen.getByText("read 5")).toBeTruthy();
  await tick(120000);
  expect(screen.getByText("read 5")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Refresh data" }));
  await tick();
  expect(screen.getByText("read 6")).toBeTruthy();
  view.rerender(<View interval={0} path="/another-view" />);
  await tick();
  expect(screen.getByText("read 7")).toBeTruthy();
  view.unmount();
  await tick(120000);
  expect(reads).toBe(7);
});

test("on-demand resources ignore the global polling interval", async () => {
  vi.useFakeTimers();
  let reads = 0;
  vi.stubGlobal("fetch", async () => response(`read ${++reads}`));
  const view = render(<View interval={5} poll={false} />);
  await tick();
  await tick(60000);
  expect(screen.getByText("read 1")).toBeTruthy();
  view.rerender(<View interval={30} poll={false} />);
  await tick(60000);
  expect(screen.getByText("read 1")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Refresh data" }));
  await tick();
  expect(screen.getByText("read 2")).toBeTruthy();
});

test("slow requests do not overlap and polling recovers after an error", async () => {
  vi.useFakeTimers();
  let finish!: (value: Response) => void;
  let reads = 0;
  vi.stubGlobal("fetch", () => {
    reads++;
    if (reads === 1)
      return new Promise<Response>((resolve) => {
        finish = resolve;
      });
    if (reads === 2) return Promise.reject(new Error("temporary outage"));
    return Promise.resolve(response("recovered"));
  });
  render(<View interval={5} />);
  await tick(20000);
  expect(reads).toBe(1);
  expect(screen.getByText("waiting")).toBeTruthy();
  await act(async () => {
    finish(response("first result"));
  });
  expect(screen.getByText("first result")).toBeTruthy();
  await tick(5000);
  expect(screen.getByRole("alert").textContent).toContain("temporary outage");
  expect(screen.getByText("first result")).toBeTruthy();
  await tick(5000);
  expect(screen.getByText("recovered")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("changing interval cancels old requests and ignores their late responses", async () => {
  vi.useFakeTimers();
  const signals: AbortSignal[] = [];
  let finish!: (value: Response) => void;
  vi.stubGlobal("fetch", (_: string, init: RequestInit) => {
    signals.push(init.signal as AbortSignal);
    if (signals.length === 1)
      return new Promise<Response>((resolve) => {
        finish = resolve;
      });
    return Promise.resolve(response("current data"));
  });
  const view = render(<View interval={10} />);
  view.rerender(<View interval={30} />);
  await tick();
  expect(signals[0].aborted).toBe(true);
  expect(screen.getByText("current data")).toBeTruthy();
  await act(async () => {
    finish(response("outdated data"));
  });
  expect(screen.getByText("current data")).toBeTruthy();
  expect(screen.queryByText("outdated data")).toBeNull();
  view.unmount();
  expect(signals[1].aborted).toBe(true);
  await tick(60000);
  expect(signals).toHaveLength(2);
});
