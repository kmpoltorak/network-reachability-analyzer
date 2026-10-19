import { Feedback, Status, Timestamp, useResource } from "./components";
import type { Incident, Page } from "./api";

interface Summary {
  states: Record<string, number>;
  agents_online: number;
  agents_total: number;
  capacity: number;
  backlog: number;
  leased: number;
  overdue: number;
  oldest_pending_seconds: number;
  active_incidents: number;
  pending_alerts: number;
  failed_alerts: number;
  counters: Record<string, number>;
  samples: {
    at: string;
    checks: number;
    successes: number;
    latency_ms: number;
  }[];
  regions: { region: string; observations: number; successes: number }[];
  updated_at: string;
}

function Trend({
  values,
  label,
  unit,
}: {
  values: number[];
  label: string;
  unit: string;
}) {
  if (!values.length) return <p className="empty">No check history yet.</p>;
  const maximum = Math.max(...values, 1);
  const points = values
    .map(
      (value, i) =>
        `${20 + (i * 560) / Math.max(1, values.length - 1)},${140 - (value / maximum) * 115}`,
    )
    .join(" ");
  return (
    <figure>
      <svg viewBox="0 0 600 160" role="img" aria-label={label}>
        <line x1="20" y1="140" x2="580" y2="140" stroke="var(--border)" />
        <line x1="20" y1="80" x2="580" y2="80" stroke="var(--line)" />
        <polyline
          points={points}
          fill="none"
          stroke="var(--accent)"
          strokeWidth="3"
        />
        <text x="22" y="18" fill="var(--muted)" fontSize="12">
          {maximum.toFixed(1)} {unit}
        </text>
      </svg>
      <figcaption className="muted">
        {label} · minute buckets from the last six hours
      </figcaption>
    </figure>
  );
}

export function Dashboard() {
  const summary = useResource<Summary>("/dashboard");
  const incidents = useResource<Page<Incident>>(
    "/incidents?limit=5&status=OPEN",
  );
  const d = summary.data;
  return (
    <>
      <div className="toolbar">
        <p className="muted">
          Independent observations. Explainable decisions.
        </p>
        <button
          onClick={() => {
            summary.refresh();
            incidents.refresh();
          }}
        >
          Refresh
        </button>
      </div>
      <Feedback error={summary.error} loading={summary.loading} />
      {d && (
        <>
          <p className={`freshness ${summary.error ? "stale" : ""}`}>
            {summary.error ? "Stale data · last success " : "Updated "}
            <Timestamp value={summary.updated?.toISOString()} /> ·{" "}
            {summary.interval
              ? `refreshes every ${summary.interval} seconds`
              : "automatic refresh off"}
          </p>
          <div className="stats-grid">
            {["UP", "DOWN", "PARTIAL", "UNKNOWN"].map((state) => (
              <article
                className={`stat stat-${state.toLowerCase()}`}
                key={state}
              >
                <Status value={state} />
                <strong>{d.states[state].toLocaleString()}</strong>
                <span>Endpoints</span>
              </article>
            ))}
          </div>
          <div className="stats-grid secondary">
            <article className="stat">
              <span>Agents online</span>
              <strong>
                {d.agents_online}
                <small> / {d.agents_total}</small>
              </strong>
              <span>{d.capacity} concurrent checks available</span>
            </article>
            <article className="stat">
              <span>Active incidents</span>
              <strong>{d.active_incidents}</strong>
              <span>Deterministic correlation</span>
            </article>
            <article className="stat">
              <span>Task backlog</span>
              <strong>{d.backlog}</strong>
              <span>
                {d.leased} leased · {d.overdue} overdue
              </span>
            </article>
            <article className="stat">
              <span>Notification queue</span>
              <strong>{d.pending_alerts}</strong>
              <span>{d.failed_alerts} failed deliveries</span>
            </article>
          </div>
          <div className="two-columns">
            <section className="panel">
              <h2>Check throughput</h2>
              <Trend
                values={d.samples.map((s) => s.checks / 60)}
                label="Checks per second, minute average"
                unit="checks/s"
              />
            </section>
            <section className="panel">
              <h2>Connection latency</h2>
              <Trend
                values={d.samples.map((s) => s.latency_ms)}
                label="Mean connection attempt duration"
                unit="ms"
              />
            </section>
          </div>
          <div className="two-columns">
            <section className="panel">
              <h2>Reachability by region</h2>
              <p className="muted">Fresh observations from healthy agents.</p>
              {d.regions.length === 0 && (
                <p className="empty">
                  Register an agent to see regional observations.
                </p>
              )}
              {d.regions.map((region) => (
                <div className="region" key={region.region}>
                  <strong>{region.region}</strong>
                  <span>
                    {region.successes} / {region.observations} successful
                  </span>
                  <meter
                    min="0"
                    max={region.observations || 1}
                    value={region.successes}
                    aria-label={`${region.region} successful observations`}
                  />
                </div>
              ))}
            </section>
            <section className="panel">
              <h2>Open incidents</h2>
              <Feedback error={incidents.error} />
              {!incidents.data?.items.length && (
                <p className="empty">No open incidents.</p>
              )}
              {incidents.data?.items.map((incident) => (
                <article className="incident-summary" key={incident.id}>
                  <Status value={incident.severity} />
                  <strong>{incident.title}</strong>
                  <small>{incident.classification.replaceAll("_", " ")}</small>
                </article>
              ))}
            </section>
          </div>
          <section className="panel">
            <h2>Controller activity</h2>
            <div className="activity-grid">
              {[
                ["Checks received", d.counters.checks_total ?? 0],
                ["Expired leases", d.counters.lease_expirations ?? 0],
                ["AI requests", d.counters.llm_requests ?? 0],
                ["AI failures", d.counters.llm_failures ?? 0],
                ["Alerts delivered", d.counters.alerts_sent ?? 0],
                [
                  "Oldest pending task (s)",
                  Math.round(d.oldest_pending_seconds),
                ],
              ].map(([label, count]) => (
                <div key={label}>
                  <span>{label}</span>
                  <strong>{Number(count).toLocaleString()}</strong>
                </div>
              ))}
            </div>
          </section>
        </>
      )}
    </>
  );
}
