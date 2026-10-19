import { useEffect, useLayoutEffect, useState } from "react";
import { api, type Session } from "./api";
import {
  Feedback,
  RefreshIntervalContext,
  refreshIntervals,
} from "./components";
import { Dashboard } from "./Dashboard";
import { Endpoints } from "./Endpoints";
import { Agents } from "./Agents";
import { Incidents } from "./Incidents";
import { Entities } from "./Entities";
import { Settings } from "./Settings";

const pages = [
  "Overview",
  "Endpoints",
  "Agents",
  "Incidents",
  "Groups",
  "Policies",
  "Alert rules",
  "Destinations",
  "Maintenance",
  "Delivery history",
  "Settings",
];

const themes = ["light", "dark", "system"];

export function App() {
  const [session, setSession] = useState<Session>();
  const [ready, setReady] = useState(false);
  const [error, setError] = useState("");
  const [page, setPage] = useState("Overview");
  const [refreshSeconds, setRefreshSeconds] = useState(() => {
    try {
      const saved = localStorage.getItem("nra.refreshSeconds");
      return (
        refreshIntervals.find((seconds) => String(seconds) === saved) ?? 10
      );
    } catch {
      return 10;
    }
  });
  const [theme, setTheme] = useState(() => {
    try {
      const saved = localStorage.getItem("nra.theme");
      return themes.find((value) => value === saved) ?? "system";
    } catch {
      return "system";
    }
  });
  useLayoutEffect(() => {
    // Apply the saved choice before painting the React interface.
    document.documentElement.dataset.theme = theme;
  }, [theme]);
  useEffect(() => {
    api<Session>("/auth/me")
      .then(setSession)
      .catch(() => {})
      .finally(() => setReady(true));
  }, []);
  if (!ready)
    return (
      <main className="login">
        <p role="status">Connecting to controller…</p>
      </main>
    );
  if (!session)
    return (
      <main className="login">
        <div className="login-card">
          <div className="brand-mark">N</div>
          <p className="eyebrow">NETWORK REACHABILITY ANALYZER</p>
          <h1>Sign in to your control plane</h1>
          <p className="muted">
            Reachability, evidence and incidents across your networks.
          </p>
          <form
            onSubmit={async (event) => {
              event.preventDefault();
              const form = new FormData(event.currentTarget);
              try {
                setSession(
                  await api<Session>("/auth/login", "POST", {
                    username: form.get("username"),
                    password: form.get("password"),
                  }),
                );
                setError("");
              } catch (error) {
                setError(String(error));
              }
            }}
          >
            <label htmlFor="username">Username</label>
            <input
              name="username"
              id="username"
              autoComplete="username"
              required
            />
            <label htmlFor="password">Password</label>
            <input
              name="password"
              id="password"
              type="password"
              autoComplete="current-password"
              required
            />
            <Feedback error={error} />
            <button className="primary" type="submit">
              Sign in
            </button>
          </form>
        </div>
      </main>
    );
  const writable = session.operator.role !== "viewer";
  const admin = session.operator.role === "admin";
  let content;
  switch (page) {
    case "Endpoints":
      content = <Endpoints writable={writable} />;
      break;
    case "Agents":
      content = <Agents admin={admin} />;
      break;
    case "Incidents":
      content = <Incidents writable={writable} admin={admin} />;
      break;
    case "Settings":
      content = <Settings admin={admin} />;
      break;
    case "Overview":
      content = <Dashboard />;
      break;
    default:
      content = (
        <Entities
          key={page}
          page={page}
          writable={page === "Groups" || page === "Policies" ? writable : admin}
        />
      );
  }
  return (
    <div className="shell">
      <aside>
        <div className="brand">
          <span className="brand-mark">N</span>
          <strong>
            Reachability<small>NETWORK CONTROL PLANE</small>
          </strong>
        </div>
        <nav aria-label="Main navigation">
          {pages.map((name) => (
            <button
              key={name}
              className={page === name ? "active" : ""}
              onClick={() => setPage(name)}
              aria-current={page === name ? "page" : undefined}
            >
              {name}
            </button>
          ))}
        </nav>
        <div className="account">
          <strong>{session.operator.username}</strong>
          <small>{session.operator.role}</small>
          <button
            onClick={async () => {
              try {
                await api("/auth/logout", "POST");
                setSession(undefined);
              } catch (error) {
                setError(String(error));
              }
            }}
          >
            Sign out
          </button>
        </div>
      </aside>
      <main>
        <header className="page-header">
          <div>
            <p className="eyebrow">NETWORK OPERATIONS</p>
            <h1>{page}</h1>
          </div>
          <div className="display-controls">
            <div className="display-control refresh-control">
              <label htmlFor="refresh-interval">Auto-refresh</label>
              <select
                id="refresh-interval"
                value={refreshSeconds}
                onChange={(event) => {
                  const seconds = Number(event.target.value);
                  setRefreshSeconds(seconds);
                  try {
                    localStorage.setItem("nra.refreshSeconds", String(seconds));
                  } catch {
                    // Storage can be disabled; keep the preference for this session.
                  }
                }}
              >
                {refreshIntervals.map((seconds) => (
                  <option key={seconds} value={seconds}>
                    {seconds ? `Every ${seconds} seconds` : "Off"}
                  </option>
                ))}
              </select>
            </div>
            <div className="display-control">
              <label htmlFor="dashboard-theme">Theme</label>
              <select
                id="dashboard-theme"
                value={theme}
                onChange={(event) => {
                  const value = event.target.value;
                  setTheme(value);
                  try {
                    localStorage.setItem("nra.theme", value);
                  } catch {
                    // Keep theme switching usable when persistent storage is blocked.
                  }
                }}
              >
                {themes.map((value) => (
                  <option key={value} value={value}>
                    {value[0].toUpperCase() + value.slice(1)}
                  </option>
                ))}
              </select>
            </div>
          </div>
        </header>
        <Feedback error={error} />
        <RefreshIntervalContext.Provider value={refreshSeconds}>
          {content}
        </RefreshIntervalContext.Provider>
      </main>
    </div>
  );
}
