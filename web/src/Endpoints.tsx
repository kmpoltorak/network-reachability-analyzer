import { useState } from "react";
import { api, type Endpoint, type Observation, type Page } from "./api";
import { confirmBulkDeletion } from "./confirmations";
import {
  ConfigForm,
  Feedback,
  Modal,
  ObservationTable,
  Pagination,
  Status,
  Timestamp,
  useResource,
  type Field,
} from "./components";

interface Entity {
  id: string;
  config: { name: string };
}
interface Transition {
  id: number;
  previous: string;
  state: string;
  reason: string;
  at: string;
}

function Detail({
  endpoint,
  close,
}: {
  endpoint: Endpoint;
  close: () => void;
}) {
  const observations = useResource<{ items: Observation[] }>(
    `/endpoints/${endpoint.id}/observations`,
  );
  const history = useResource<{ items: Transition[] }>(
    `/endpoints/${endpoint.id}/history`,
  );
  return (
    <Modal title={endpoint.name} close={close}>
      <p>
        <Status value={endpoint.state} /> {endpoint.reason}
      </p>
      <p className="muted">
        Last aggregation: <Timestamp value={endpoint.updated_at} />
      </p>
      <h3>Per-agent observations</h3>
      <Feedback error={observations.error} loading={observations.loading} />
      <ObservationTable items={observations.data?.items ?? []} />
      <h3>State transitions</h3>
      <Feedback error={history.error} />
      {history.data?.items.map((item) => (
        <article className="timeline-event" key={item.id}>
          <Timestamp value={item.at} />
          <p>
            {item.previous} → <Status value={item.state} />
          </p>
          <small>{item.reason}</small>
        </article>
      ))}
      {!history.data?.items.length && (
        <p className="empty">No state transitions recorded.</p>
      )}
    </Modal>
  );
}

interface ImportPreview {
  endpoints: Endpoint[];
  errors: { row: number; error: string }[];
  duplicates: number;
}

function Import({ close, done }: { close: () => void; done: () => void }) {
  const [format, setFormat] = useState("text");
  const [data, setData] = useState("");
  const [hosts, setHosts] = useState("");
  const [ports, setPorts] = useState("");
  const [cartesian, setCartesian] = useState(false);
  const [preview, setPreview] = useState<ImportPreview>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const request = { format, data, hosts, ports, cartesian };
  const read = async (
    file: File | undefined,
    write: (value: string) => void,
  ) => {
    if (!file) return;
    if (file.size > 1048576) {
      setError("File exceeds 1 MiB");
      return;
    }
    write(await file.text());
    setPreview(undefined);
  };
  return (
    <Modal title="Import endpoints" close={close}>
      <p className="muted">
        Up to 10,000 endpoints per import. Existing host/port pairs are skipped.
      </p>
      <label htmlFor="import-format">Format</label>
      <select
        id="import-format"
        value={format}
        onChange={(e) => {
          setFormat(e.target.value);
          setPreview(undefined);
        }}
      >
        <option value="text">Text: host:port</option>
        <option value="csv">CSV: host,port,name</option>
        <option value="yaml">YAML: endpoints list</option>
        <option value="cartesian">Separate hosts.txt × ports.txt</option>
      </select>
      {format === "cartesian" ? (
        <>
          <label htmlFor="hosts-file">hosts.txt</label>
          <input
            id="hosts-file"
            type="file"
            onChange={(e) => void read(e.target.files?.[0], setHosts)}
          />
          <textarea
            aria-label="Hosts"
            value={hosts}
            onChange={(e) => {
              setHosts(e.target.value);
              setPreview(undefined);
            }}
            placeholder="example.com&#10;example.net"
          />
          <label htmlFor="ports-file">ports.txt</label>
          <input
            id="ports-file"
            type="file"
            onChange={(e) => void read(e.target.files?.[0], setPorts)}
          />
          <textarea
            aria-label="Ports"
            value={ports}
            onChange={(e) => {
              setPorts(e.target.value);
              setPreview(undefined);
            }}
            placeholder="80&#10;443"
          />
          <label className="check">
            <input
              type="checkbox"
              checked={cartesian}
              onChange={(e) => {
                setCartesian(e.target.checked);
                setPreview(undefined);
              }}
            />
            Create every host/port combination
          </label>
        </>
      ) : (
        <>
          <label htmlFor="import-file">Choose a file</label>
          <input
            id="import-file"
            type="file"
            onChange={(e) => void read(e.target.files?.[0], setData)}
          />
          <label htmlFor="import-data">Or paste content</label>
          <textarea
            id="import-data"
            rows={8}
            value={data}
            onChange={(e) => {
              setData(e.target.value);
              setPreview(undefined);
            }}
            placeholder="example.com:443"
          />
        </>
      )}
      <Feedback error={error} />
      <div className="actions">
        <button
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            setError("");
            try {
              setPreview(
                await api<ImportPreview>("/import/preview", "POST", request),
              );
            } catch (error) {
              setError(String(error));
            } finally {
              setBusy(false);
            }
          }}
        >
          Validate and preview
        </button>
        <button
          className="primary"
          disabled={
            busy ||
            !preview ||
            preview.errors.length > 0 ||
            preview.endpoints.length === 0
          }
          onClick={async () => {
            setBusy(true);
            try {
              await api("/import/apply", "POST", request);
              done();
            } catch (error) {
              setError(String(error));
            } finally {
              setBusy(false);
            }
          }}
        >
          Import validated endpoints
        </button>
      </div>
      {preview && (
        <section>
          <h3>
            {preview.endpoints.length} new · {preview.duplicates} duplicates ·{" "}
            {preview.errors.length} errors
          </h3>
          {preview.errors.slice(0, 50).map((problem, i) => (
            <p className="error" key={i}>
              Row {problem.row}: {problem.error}
            </p>
          ))}
          <ul>
            {preview.endpoints.slice(0, 50).map((e) => (
              <li key={e.id}>{e.name}</li>
            ))}
          </ul>
          {preview.endpoints.length > 50 && (
            <p>Showing the first 50 endpoints.</p>
          )}
        </section>
      )}
    </Modal>
  );
}

export function Endpoints({ writable }: { writable: boolean }) {
  const [search, setSearch] = useState("");
  const [state, setState] = useState("");
  const [group, setGroup] = useState("");
  const [sort, setSort] = useState("host");
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState<Partial<Endpoint>>();
  const [detail, setDetail] = useState<Endpoint>();
  const [importing, setImporting] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const params = new URLSearchParams({
    search,
    state,
    group,
    sort,
    offset: String(offset),
  });
  const resource = useResource<Page<Endpoint>>(`/endpoints?${params}`);
  const selectedIDs =
    resource.data?.items.filter((e) => selected.has(e.id)).map((e) => e.id) ??
    [];
  const policies = useResource<Page<Entity>>("/policies?limit=200");
  const groups = useResource<Page<Entity>>("/groups?limit=200");
  const fields: Field[] = [
    { key: "name", label: "Display name" },
    { key: "host", label: "Hostname or IP address", required: true },
    {
      key: "port",
      label: "TCP port",
      type: "number",
      required: true,
      min: 1,
      max: 65535,
    },
    {
      key: "policy_id",
      label: "Monitoring policy",
      type: "select",
      options: policies.data?.items.map((p) => ({
        value: p.id,
        label: p.config.name,
      })),
    },
    {
      key: "group_id",
      label: "Target group",
      type: "select",
      options: [
        { value: "", label: "No group" },
        ...(groups.data?.items.map((g) => ({
          value: g.id,
          label: g.config.name,
        })) ?? []),
      ],
    },
    { key: "enabled", label: "Monitoring enabled", type: "boolean" },
    {
      key: "labels",
      label: "Labels",
      type: "json",
      help: 'JSON object, for example {"service":"example"}',
    },
  ];
  return (
    <>
      <div className="toolbar">
        <p className="muted">
          TCP targets and their latest multi-location evidence.
        </p>
        {writable && (
          <div className="actions">
            <button onClick={() => setImporting(true)}>Bulk import</button>
            <button
              className="primary"
              onClick={() =>
                setEditing({
                  port: 443,
                  enabled: true,
                  policy_id: "default",
                  group_id: "",
                  labels: {},
                })
              }
            >
              Add endpoint
            </button>
          </div>
        )}
      </div>
      <div className="filters">
        <input
          aria-label="Search endpoints"
          placeholder="Search name or host…"
          value={search}
          onChange={(e) => {
            setSearch(e.target.value);
            setOffset(0);
            setSelected(new Set());
          }}
        />
        <select
          aria-label="Filter state"
          value={state}
          onChange={(e) => {
            setState(e.target.value);
            setOffset(0);
            setSelected(new Set());
          }}
        >
          <option value="">All states</option>
          {["UP", "DOWN", "PARTIAL", "UNKNOWN"].map((s) => (
            <option key={s}>{s}</option>
          ))}
        </select>
        <select
          aria-label="Filter group"
          value={group}
          onChange={(e) => {
            setGroup(e.target.value);
            setOffset(0);
            setSelected(new Set());
          }}
        >
          <option value="">All groups</option>
          {groups.data?.items.map((g) => (
            <option value={g.id} key={g.id}>
              {g.config.name}
            </option>
          ))}
        </select>
        <select
          aria-label="Sort endpoints"
          value={sort}
          onChange={(e) => {
            setSort(e.target.value);
            setSelected(new Set());
          }}
        >
          {["host", "name", "port", "state"].map((value) => (
            <option key={value} value={value}>
              Sort: {value}
            </option>
          ))}
        </select>
      </div>
      <Feedback error={error || resource.error} loading={resource.loading} />
      {writable && selectedIDs.length > 0 && (
        <div className="toolbar">
          <span>{selectedIDs.length} selected</span>
          <div className="actions">
            {["enable", "disable", "delete"].map((action) => (
              <button
                key={action}
                disabled={busy}
                onClick={async () => {
                  if (
                    action === "delete"
                      ? !confirmBulkDeletion(selectedIDs.length, "endpoints")
                      : !confirm(
                          `${action} ${selectedIDs.length} selected endpoints?`,
                        )
                  )
                    return;
                  setBusy(true);
                  setError("");
                  try {
                    await api("/endpoints/bulk", "POST", {
                      ids: selectedIDs,
                      action,
                    });
                    setSelected(new Set());
                    resource.refresh();
                  } catch (error) {
                    setError(String(error));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                {action}
              </button>
            ))}
          </div>
        </div>
      )}
      <section className="panel table-scroll">
        <table>
          <thead>
            <tr>
              {writable && (
                <th>
                  <input
                    type="checkbox"
                    aria-label="Select all endpoints on this page"
                    disabled={busy || !resource.data?.items.length}
                    checked={
                      !!resource.data?.items.length &&
                      selectedIDs.length === resource.data.items.length
                    }
                    onChange={(event) =>
                      setSelected(
                        new Set(
                          event.target.checked
                            ? resource.data?.items.map((e) => e.id)
                            : [],
                        ),
                      )
                    }
                  />
                </th>
              )}
              <th>Endpoint</th>
              <th>Reachability</th>
              <th>Reason</th>
              <th>Monitoring</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {resource.data?.items.map((e) => (
              <tr key={e.id}>
                {writable && (
                  <td>
                    <input
                      type="checkbox"
                      aria-label={`Select ${e.name}`}
                      disabled={busy}
                      checked={selected.has(e.id)}
                      onChange={(event) =>
                        setSelected((previous) => {
                          const next = new Set(previous);
                          if (event.target.checked) next.add(e.id);
                          else next.delete(e.id);
                          return next;
                        })
                      }
                    />
                  </td>
                )}
                <td>
                  <button className="text-button" onClick={() => setDetail(e)}>
                    {e.name}
                  </button>
                  <small>
                    <code>
                      {e.host}:{e.port}
                    </code>
                  </small>
                </td>
                <td>
                  <Status value={e.state} />
                </td>
                <td className="reason">{e.reason}</td>
                <td>{e.enabled ? "Enabled" : "Disabled"}</td>
                <td>
                  <div className="actions">
                    <button onClick={() => setDetail(e)}>Evidence</button>
                    {writable && (
                      <>
                        <button disabled={busy} onClick={() => setEditing(e)}>
                          Edit
                        </button>
                        <button
                          disabled={busy}
                          onClick={async () => {
                            if (!confirm(`Delete endpoint ${e.name}?`)) return;
                            setBusy(true);
                            setError("");
                            try {
                              await api(`/endpoints/${e.id}`, "DELETE");
                              setSelected(
                                (previous) =>
                                  new Set(
                                    [...previous].filter((id) => id !== e.id),
                                  ),
                              );
                              resource.refresh();
                            } catch (error) {
                              setError(String(error));
                            } finally {
                              setBusy(false);
                            }
                          }}
                        >
                          Delete
                        </button>
                      </>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {resource.data?.items.length === 0 && (
          <p className="empty">
            No endpoints found. Add a target or import a file.
          </p>
        )}
      </section>
      <Pagination
        total={resource.data?.total ?? 0}
        offset={offset}
        setOffset={(value) => {
          setOffset(value);
          setSelected(new Set());
        }}
      />
      {editing && (
        <Modal
          title={editing.id ? "Edit endpoint" : "Add endpoint"}
          close={() => setEditing(undefined)}
        >
          <ConfigForm
            fields={fields}
            initial={editing}
            save={async (value) => {
              await api(
                `/endpoints${editing.id ? `/${editing.id}` : ""}`,
                editing.id ? "PUT" : "POST",
                value,
              );
              setEditing(undefined);
              resource.refresh();
            }}
          />
        </Modal>
      )}
      {detail && (
        <Detail endpoint={detail} close={() => setDetail(undefined)} />
      )}
      {importing && (
        <Import
          close={() => setImporting(false)}
          done={() => {
            setImporting(false);
            resource.refresh();
          }}
        />
      )}
    </>
  );
}
