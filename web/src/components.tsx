import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { api } from "./api";

export const refreshIntervals = [0, 5, 10, 30, 60];
export const RefreshIntervalContext = createContext(10);

export function useResource<T>(path: string, poll = true) {
  const seconds = useContext(RefreshIntervalContext);
  const interval = poll ? seconds : 0;
  const [data, setData] = useState<T>();
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [updated, setUpdated] = useState<Date>();
  const [revision, setRevision] = useState(0);
  const refresh = useCallback(() => setRevision((value) => value + 1), []);
  useEffect(() => {
    const controller = new AbortController();
    let running = false;
    const load = async () => {
      if (running) return;
      running = true;
      try {
        const value = await api<T>(path, "GET", undefined, controller.signal);
        if (controller.signal.aborted) return;
        setData(value);
        setError("");
        setUpdated(new Date());
      } catch (error) {
        if (!controller.signal.aborted) setError(String(error));
      } finally {
        running = false;
        if (!controller.signal.aborted) setLoading(false);
      }
    };
    setLoading(true);
    void load();
    const timer = interval
      ? setInterval(() => void load(), interval * 1000)
      : undefined;
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [path, revision, interval]);
  return { data, error, loading, updated, refresh, interval };
}

export function Status({ value }: { value: string }) {
  return (
    <span className={`status status-${value.toLowerCase()}`}>
      {value.replaceAll("_", " ")}
    </span>
  );
}

export function Feedback({
  error,
  loading,
}: {
  error?: string;
  loading?: boolean;
}) {
  return (
    <>
      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}
      {loading && (
        <p role="status" className="muted">
          Loading…
        </p>
      )}
    </>
  );
}

export function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  useEffect(() => {
    dialog.current?.showModal();
    const previous = document.activeElement as HTMLElement | null;
    return () => previous?.focus();
  }, []);
  return (
    <dialog ref={dialog} aria-labelledby={heading} onCancel={close}>
      <div className="dialog-heading">
        <h2 id={heading}>{title}</h2>
        <button aria-label="Close dialog" onClick={close}>
          ×
        </button>
      </div>
      {children}
    </dialog>
  );
}

export function Help({
  label,
  text,
  id,
}: {
  label: string;
  text: string;
  id: string;
}) {
  const container = useRef<HTMLSpanElement>(null);
  const [mode, setMode] = useState<"closed" | "hover" | "pinned">("closed");
  useEffect(() => {
    if (mode === "closed") return;
    const outside = (event: PointerEvent) => {
      if (!container.current?.contains(event.target as Node)) setMode("closed");
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        setMode("closed");
      }
    };
    document.addEventListener("pointerdown", outside);
    // Capture Escape before the containing dialog handles it as a close request.
    document.addEventListener("keydown", escape, true);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("keydown", escape, true);
    };
  }, [mode]);
  return (
    <span
      ref={container}
      className="field-help"
      onMouseEnter={() =>
        setMode((value) => (value === "closed" ? "hover" : value))
      }
      onMouseLeave={() =>
        setMode((value) => (value === "hover" ? "closed" : value))
      }
    >
      <button
        type="button"
        className="help-button"
        aria-label={`Help for ${label}`}
        aria-expanded={mode !== "closed"}
        aria-controls={id}
        aria-describedby={id}
        onFocus={() =>
          setMode((value) => (value === "closed" ? "hover" : value))
        }
        onBlur={() => setMode("closed")}
        onClick={() =>
          setMode((value) => (value === "pinned" ? "closed" : "pinned"))
        }
      >
        ?
      </button>
      <span
        id={id}
        role="tooltip"
        className="help-tooltip"
        hidden={mode === "closed"}
      >
        {text}
      </span>
    </span>
  );
}

export function FieldLabel({
  label,
  htmlFor,
  help,
  required,
}: {
  label: string;
  htmlFor: string;
  help: string;
  required?: boolean;
}) {
  return (
    <div className="field-heading">
      <label htmlFor={htmlFor}>{label}</label>
      {required && <span aria-hidden="true">*</span>}
      <Help label={label} text={help} id={`${htmlFor}-help`} />
    </div>
  );
}

export interface Field {
  key: string;
  label: string;
  type?:
    | "text"
    | "number"
    | "boolean"
    | "select"
    | "json"
    | "list"
    | "password"
    | "datetime-local";
  options?: { value: string; label: string }[];
  help: string;
  required?: boolean;
  min?: number;
  max?: number;
  step?: number | "any";
}

export function ConfigForm({
  fields,
  initial,
  save,
  label = "Save",
}: {
  fields: Field[];
  initial: Record<string, unknown>;
  save: (value: Record<string, unknown>) => Promise<void>;
  label?: string;
}) {
  const [values, setValues] = useState<Record<string, unknown>>(() => {
    const result = { ...initial };
    for (const field of fields) {
      if (field.type === "json")
        result[field.key] = JSON.stringify(initial[field.key] ?? {}, null, 2);
      if (field.type === "list")
        result[field.key] = ((initial[field.key] as string[]) ?? []).join(", ");
      if (field.type === "datetime-local" && initial[field.key]) {
        const date = new Date(String(initial[field.key]));
        result[field.key] = new Date(
          date.getTime() - date.getTimezoneOffset() * 60000,
        )
          .toISOString()
          .slice(0, 16);
      }
    }
    return result;
  });
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const prefix = useId();
  return (
    <form
      onSubmit={async (event) => {
        event.preventDefault();
        setError("");
        setBusy(true);
        try {
          const result: Record<string, unknown> = {};
          for (const field of fields) {
            let value = values[field.key];
            if (field.type === "json") {
              try {
                value = JSON.parse(String(value));
              } catch {
                throw new Error(`${field.label} must be valid JSON`);
              }
            }
            if (field.type === "list")
              value = String(value ?? "")
                .split(",")
                .map((s) => s.trim())
                .filter(Boolean);
            if (field.type === "number") value = Number(value ?? 0);
            if (field.type === "boolean") value = Boolean(value);
            if (field.type === "datetime-local")
              value = new Date(String(value)).toISOString();
            result[field.key] = value ?? "";
          }
          await save(result);
        } catch (error) {
          setError(String(error));
        } finally {
          setBusy(false);
        }
      }}
    >
      <div className="form-grid">
        {fields.map((field) => {
          const id = `${prefix}-${field.key}`;
          const value = values[field.key];
          const update = (value: unknown) =>
            setValues((previous) => ({ ...previous, [field.key]: value }));
          return (
            <div
              className={`field ${field.type === "json" ? "wide" : ""}`}
              key={field.key}
            >
              <FieldLabel
                label={field.label}
                htmlFor={id}
                help={field.help}
                required={field.required}
              />
              {field.type === "boolean" ? (
                <input
                  id={id}
                  aria-describedby={`${id}-help`}
                  type="checkbox"
                  checked={Boolean(value)}
                  onChange={(e) => update(e.target.checked)}
                />
              ) : field.type === "select" ? (
                <select
                  id={id}
                  aria-describedby={`${id}-help`}
                  value={String(value ?? "")}
                  onChange={(e) => update(e.target.value)}
                  required={field.required}
                >
                  {field.options?.map((option) => (
                    <option key={option.value} value={option.value}>
                      {option.label}
                    </option>
                  ))}
                </select>
              ) : field.type === "json" ? (
                <textarea
                  id={id}
                  aria-describedby={`${id}-help`}
                  rows={4}
                  value={String(value)}
                  onChange={(e) => update(e.target.value)}
                  spellCheck={false}
                />
              ) : (
                <input
                  id={id}
                  aria-describedby={`${id}-help`}
                  type={field.type === "list" ? "text" : (field.type ?? "text")}
                  value={String(value ?? "")}
                  onChange={(e) => update(e.target.value)}
                  required={field.required}
                  min={field.min}
                  max={field.max}
                  step={field.step}
                  autoComplete={
                    field.type === "password" ? "new-password" : "off"
                  }
                />
              )}
            </div>
          );
        })}
      </div>
      <Feedback error={error} />
      <button className="primary" type="submit" disabled={busy}>
        {busy ? "Saving…" : label}
      </button>
    </form>
  );
}

export function Pagination({
  total,
  offset,
  setOffset,
}: {
  total: number;
  offset: number;
  setOffset: (value: number) => void;
}) {
  return (
    <div className="pagination">
      <span>
        {total === 0
          ? "No results"
          : `${offset + 1}–${Math.min(offset + 50, total)} of ${total}`}
      </span>
      <button
        disabled={offset === 0}
        onClick={() => setOffset(Math.max(0, offset - 50))}
      >
        Previous
      </button>
      <button
        disabled={offset + 50 >= total}
        onClick={() => setOffset(offset + 50)}
      >
        Next
      </button>
    </div>
  );
}

export function Timestamp({ value }: { value?: string }) {
  return value ? (
    <time dateTime={value} title={value}>
      {new Date(value).toLocaleString()}
    </time>
  ) : (
    <>—</>
  );
}

export function ObservationTable({
  items,
}: {
  items: import("./api").Observation[];
}) {
  return (
    <div className="table-scroll">
      <table>
        <thead>
          <tr>
            <th>Agent / region</th>
            <th>Result</th>
            <th>Latency</th>
            <th>Scheduled</th>
            <th>Agent health</th>
          </tr>
        </thead>
        <tbody>
          {items.map((o) => (
            <tr key={o.task_id}>
              <td>
                <code>{o.agent_id.slice(0, 8)}</code>
                <small>
                  {o.region} / {o.network}
                </small>
              </td>
              <td>
                <Status value={o.class} />
              </td>
              <td>{o.latency_ms.toFixed(2)} ms</td>
              <td>
                <Timestamp value={o.scheduled_at} />
              </td>
              <td>{o.agent_healthy ? "Healthy" : "Unavailable"}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {items.length === 0 && <p className="empty">No observations yet.</p>}
    </div>
  );
}
