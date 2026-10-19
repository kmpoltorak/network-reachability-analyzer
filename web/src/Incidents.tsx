import { useState } from "react";
import { api, type Analysis, type Incident, type Page } from "./api";
import { confirmBulkDeletion } from "./confirmations";
import {
  Feedback,
  Modal,
  ObservationTable,
  Pagination,
  Status,
  Timestamp,
  useResource,
} from "./components";

interface Event {
  kind: string;
  note: string;
  actor: string;
  at: string;
}

function confirmDeletion(count: number) {
  return confirm(
    `Permanently delete ${count} resolved incident(s), their timelines, AI analyses and delivery history? This cannot be undone. An ongoing fault can create a new incident.`,
  );
}

function Detail({
  id,
  close,
  writable,
  admin,
}: {
  id: string;
  close: () => void;
  writable: boolean;
  admin: boolean;
}) {
  const incident = useResource<Incident>(`/incidents/${id}`);
  const timeline = useResource<{ items: Event[] }>(`/incidents/${id}/timeline`);
  const analyses = useResource<{ items: Analysis[] }>(
    `/incidents/${id}/analyses`,
  );
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [deleting, setDeleting] = useState(false);
  const action = async (action: string) => {
    if (action === "resolve" && !confirm("Resolve this incident manually?"))
      return;
    try {
      await api(`/incidents/${id}/actions`, "POST", { action, note });
      setNote("");
      incident.refresh();
      timeline.refresh();
    } catch (error) {
      setError(String(error));
    }
  };
  const i = incident.data;
  return (
    <Modal title={i?.title ?? "Incident evidence"} close={close}>
      <Feedback error={error || incident.error} loading={incident.loading} />
      {i && (
        <>
          <div className="actions">
            <Status value={i.status} />
            <Status value={i.severity} />
          </div>
          <p className="classification">
            {i.classification.replaceAll("_", " ")}
          </p>
          <p className="muted">
            This classification is a hypothesis. Evidence version{" "}
            {i.evidence_version} · opened <Timestamp value={i.opened_at} />
          </p>
          <div className="two-columns">
            <section>
              <h3>Observed facts</h3>
              <ul>
                {i.evidence.facts?.map((fact) => (
                  <li key={fact}>{fact}</li>
                ))}
              </ul>
            </section>
            <section>
              <h3>Contradictions and missing evidence</h3>
              <ul>
                {i.evidence.contradictions?.map((fact) => (
                  <li key={fact}>{fact}</li>
                ))}
              </ul>
              {!i.evidence.contradictions?.length && (
                <p className="muted">None recorded by the rule.</p>
              )}
            </section>
          </div>
          <h3>Affected endpoints</h3>
          <p>
            {i.evidence.affected_endpoint_count ||
              i.evidence.endpoint_ids.length}{" "}
            affected · {i.evidence.endpoint_ids.length} representative endpoint
            IDs
          </p>
          <div className="id-list">
            {i.evidence.endpoint_ids.map((id) => (
              <code key={id}>{id}</code>
            ))}
          </div>
          <h3>Supporting observations</h3>
          <ObservationTable items={i.evidence.observations ?? []} />
          {writable && (
            <section className="panel inset">
              <h3>Operator actions</h3>
              <label htmlFor="incident-note">Note</label>
              <textarea
                id="incident-note"
                maxLength={4000}
                value={note}
                onChange={(e) => setNote(e.target.value)}
              />
              <div className="actions">
                <button
                  disabled={!note.trim()}
                  onClick={() => void action("note")}
                >
                  Add note
                </button>
                {i.status !== "RESOLVED" ? (
                  <>
                    <button onClick={() => void action("acknowledge")}>
                      Acknowledge
                    </button>
                    <button onClick={() => void action("resolve")}>
                      Resolve
                    </button>
                  </>
                ) : (
                  <button onClick={() => void action("reopen")}>Reopen</button>
                )}
              </div>
              {admin && i.status === "RESOLVED" && (
                <button
                  className="danger"
                  disabled={deleting}
                  onClick={async () => {
                    if (!confirmDeletion(1)) return;
                    setDeleting(true);
                    try {
                      await api(`/incidents/${id}`, "DELETE");
                      close();
                    } catch (error) {
                      setError(String(error));
                      incident.refresh();
                    } finally {
                      setDeleting(false);
                    }
                  }}
                >
                  {deleting ? "Deleting…" : "Delete incident"}
                </button>
              )}
            </section>
          )}
          <section className="panel inset">
            <div className="toolbar">
              <h3>AI analysis</h3>
              {writable && (
                <button
                  onClick={async () => {
                    try {
                      await api(`/incidents/${id}/analyses`, "POST");
                      analyses.refresh();
                    } catch (error) {
                      setError(String(error));
                    }
                  }}
                >
                  Request analysis
                </button>
              )}
            </div>
            <p className="advisory">
              Advisory only. Model confidence is qualitative and is not a
              calibrated probability. Monitoring and alerts use deterministic
              rules.
            </p>
            <Feedback error={analyses.error} />
            {!analyses.data?.items.length && (
              <p className="empty">
                No analyses. AI is optional and may be disabled by the
                administrator.
              </p>
            )}
            {analyses.data?.items.map((a) => (
              <article className="analysis" key={a.id}>
                <div className="toolbar">
                  <Status value={a.status} />
                  <small>
                    {a.provider} / {a.model} · evidence v{a.evidence_version} ·{" "}
                    <Timestamp value={a.created_at} />
                  </small>
                </div>
                {a.error && <p className="error">{a.error}</p>}
                {a.output && (
                  <>
                    <p>{a.output.summary}</p>
                    {a.output.insufficient_evidence && (
                      <p className="advisory">
                        The model reports insufficient evidence.
                      </p>
                    )}
                    {a.output.hypotheses.map((h, index) => (
                      <div key={index} className="hypothesis">
                        <strong>{h.description}</strong>
                        <small>Confidence assessment: {h.confidence}</small>
                        <p>
                          Supporting observations:{" "}
                          {h.supporting_evidence.join(", ") || "None"}
                        </p>
                        <p>
                          Contradicting observations:{" "}
                          {h.contradicting_evidence.join(", ") || "None"}
                        </p>
                      </div>
                    ))}
                    {[
                      ["Suggested diagnostics", a.output.diagnostic_actions],
                      ["Suggested remediation", a.output.remediation_actions],
                      [
                        "Additional measurements needed",
                        a.output.additional_measurements,
                      ],
                    ].map(([heading, items]) => (
                      <div key={String(heading)}>
                        <h4>{heading}</h4>
                        <ul>
                          {(items as string[]).map((item) => (
                            <li key={item}>{item}</li>
                          ))}
                        </ul>
                      </div>
                    ))}
                    <small>
                      {a.input_tokens} input / {a.output_tokens} output tokens ·
                      estimated cost {a.estimated_cost.toFixed(6)}
                    </small>
                  </>
                )}
              </article>
            ))}
          </section>
          <h3>Timeline</h3>
          <Feedback error={timeline.error} />
          {timeline.data?.items.map((event, index) => (
            <article className="timeline-event" key={index}>
              <Timestamp value={event.at} />
              <strong>
                {event.kind} · {event.actor}
              </strong>
              <p>
                {event.actor === "correlation" &&
                ["OPENED", "REOPENED", "EVIDENCE_CHANGED"].includes(event.kind)
                  ? event.note.replaceAll("_", " ")
                  : event.note}
              </p>
            </article>
          ))}
        </>
      )}
    </Modal>
  );
}

export function Incidents({
  writable,
  admin,
}: {
  writable: boolean;
  admin: boolean;
}) {
  const [status, setStatus] = useState("");
  const [search, setSearch] = useState("");
  const [offset, setOffset] = useState(0);
  const [selected, setSelected] = useState<string>();
  const [marked, setMarked] = useState<string[]>([]);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const query = new URLSearchParams({ status, search, offset: String(offset) });
  const resource = useResource<Page<Incident>>(`/incidents?${query}`);
  const eligible =
    resource.data?.items.filter((i) => i.status === "RESOLVED") ?? [];
  const selectedIDs = eligible
    .filter((i) => marked.includes(i.id))
    .map((i) => i.id);
  return (
    <>
      <p className="muted">
        Correlated evidence and operator decisions, with or without AI.
      </p>
      <div className="filters">
        <input
          aria-label="Search incidents"
          placeholder="Search incidents…"
          value={search}
          onChange={(e) => {
            setSearch(e.target.value);
            setOffset(0);
            setMarked([]);
          }}
        />
        <select
          aria-label="Incident status"
          value={status}
          onChange={(e) => {
            setStatus(e.target.value);
            setOffset(0);
            setMarked([]);
          }}
        >
          <option value="">All states</option>
          {["OPEN", "ACKNOWLEDGED", "RESOLVED"].map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
        {admin && (
          <button
            className="danger"
            disabled={deleting || selectedIDs.length === 0}
            onClick={async () => {
              if (
                !confirmBulkDeletion(selectedIDs.length, "resolved incidents")
              )
                return;
              setDeleting(true);
              setError("");
              try {
                await api("/incidents/bulk-delete", "POST", {
                  ids: selectedIDs,
                });
                setMarked([]);
                setOffset(0);
              } catch (error) {
                setError(String(error));
              } finally {
                setDeleting(false);
                resource.refresh();
              }
            }}
          >
            Delete selected ({selectedIDs.length})
          </button>
        )}
      </div>
      <Feedback error={error || resource.error} loading={resource.loading} />
      <section className="panel table-scroll">
        <table>
          <thead>
            <tr>
              {admin && (
                <th>
                  <input
                    type="checkbox"
                    aria-label="Select all resolved incidents on this page"
                    disabled={deleting || eligible.length === 0}
                    checked={
                      eligible.length > 0 &&
                      selectedIDs.length === eligible.length
                    }
                    onChange={(e) =>
                      setMarked(
                        e.target.checked ? eligible.map((i) => i.id) : [],
                      )
                    }
                  />
                </th>
              )}
              <th>Incident</th>
              <th>Severity</th>
              <th>State</th>
              <th>Affected endpoints</th>
              <th>Updated</th>
            </tr>
          </thead>
          <tbody>
            {resource.data?.items.map((i) => (
              <tr key={i.id}>
                {admin && (
                  <td>
                    <input
                      type="checkbox"
                      aria-label={`Select ${i.title}`}
                      disabled={deleting || i.status !== "RESOLVED"}
                      checked={selectedIDs.includes(i.id)}
                      onChange={(e) =>
                        setMarked(
                          e.target.checked
                            ? [...marked, i.id]
                            : marked.filter((id) => id !== i.id),
                        )
                      }
                    />
                  </td>
                )}
                <td>
                  <button
                    className="text-button"
                    onClick={() => setSelected(i.id)}
                  >
                    {i.title}
                  </button>
                  <small>{i.classification.replaceAll("_", " ")}</small>
                </td>
                <td>
                  <Status value={i.severity} />
                </td>
                <td>
                  <Status value={i.status} />
                </td>
                <td>
                  {i.evidence.affected_endpoint_count ||
                    i.evidence.endpoint_ids.length}
                </td>
                <td>
                  <Timestamp value={i.updated_at} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {resource.data?.items.length === 0 && (
          <p className="empty">No matching incidents.</p>
        )}
      </section>
      <Pagination
        total={resource.data?.total ?? 0}
        offset={offset}
        setOffset={(value) => {
          setOffset(value);
          setMarked([]);
        }}
      />
      {selected && (
        <Detail
          id={selected}
          close={() => {
            setSelected(undefined);
            resource.refresh();
          }}
          writable={writable}
          admin={admin}
        />
      )}
    </>
  );
}
