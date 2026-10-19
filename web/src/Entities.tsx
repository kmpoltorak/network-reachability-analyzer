import { useState } from "react";
import { api, type Page } from "./api";
import { confirmBulkDeletion } from "./confirmations";
import {
  ConfigForm,
  Feedback,
  Modal,
  Pagination,
  Status,
  Timestamp,
  useResource,
  type Field,
} from "./components";

interface Entity {
  id: string;
  config: Record<string, unknown>;
}
interface Spec {
  resource: string;
  defaults: Record<string, unknown>;
  fields: Field[];
  description: string;
}

const specs: Record<string, Spec> = {
  Groups: {
    resource: "groups",
    defaults: { labels: {} },
    description: "Organize endpoints and route notifications by target group.",
    fields: [
      {
        key: "name",
        label: "Group name",
        help: "Display name used to organize endpoints and select their group in the endpoint form.",
        required: true,
      },
      {
        key: "labels",
        label: "Labels",
        help: "Metadata stored with this group. Notification label matching uses endpoint labels; group routing uses the target group ID.",
        type: "json",
      },
    ],
  },
  Policies: {
    resource: "policies",
    defaults: {
      mode: "sharded",
      interval_seconds: 600,
      timeout_ms: 5000,
      replicas: 1,
      quorum: 1,
      freshness_seconds: 1200,
      selector: {},
    },
    description:
      "Sharded mode assigns one agent. Replicated mode compares independent locations. Missing observations never count as failed TCP checks.",
    fields: [
      {
        key: "name",
        label: "Policy name",
        help: "Display name for this monitoring policy, from 1 to 100 bytes.",
        required: true,
      },
      {
        key: "mode",
        label: "Monitoring mode",
        help: "Sharded mode assigns one agent per round. Replicated mode compares several eligible agents; set the replication factor and quorum accordingly.",
        type: "select",
        options: [
          { value: "sharded", label: "Sharded" },
          { value: "replicated", label: "Replicated" },
        ],
      },
      {
        key: "interval_seconds",
        label: "Interval (seconds)",
        help: "Time between monitoring rounds, from 1 to 604800 seconds. The connection deadline must not exceed the interval.",
        type: "number",
        min: 1,
        max: 604800,
        required: true,
      },
      {
        key: "timeout_ms",
        label: "Connection deadline (ms)",
        help: "Overall DNS and TCP connection deadline, from 1 to 60000 milliseconds and no longer than the monitoring interval.",
        type: "number",
        min: 1,
        max: 60000,
        required: true,
      },
      {
        key: "replicas",
        label: "Replication factor",
        help: "Number of agents requested per round, from 1 to 16. Sharded mode requires 1. Fewer available agents leave missing evidence rather than fabricated failures.",
        type: "number",
        min: 1,
        max: 16,
        required: true,
      },
      {
        key: "quorum",
        label: "Required fresh observations",
        help: "Minimum fresh observations needed for a quorum, no greater than the replication factor. Sharded mode requires 1. Missing observations do not count as failed TCP connections.",
        type: "number",
        min: 1,
        max: 16,
        required: true,
      },
      {
        key: "freshness_seconds",
        label: "Freshness window (seconds)",
        help: "Maximum age of observations considered fresh. Must cover the monitoring interval and be no greater than 14 days. The agent must also be healthy.",
        type: "number",
        min: 1,
        required: true,
      },
      {
        key: "selector",
        label: "Required agent labels",
        type: "json",
        help: 'For example {"network":"example"}; an empty object permits all otherwise eligible agents.',
      },
    ],
  },
  "Alert rules": {
    resource: "alert_rules",
    defaults: {
      enabled: true,
      severities: ["warning", "critical"],
      classifications: [],
      labels: {},
      destinations: [],
      cooldown_seconds: 300,
      recovery: true,
      maintenance_ids: [],
      escalations: [],
    },
    description:
      "Rules work without AI. Acknowledgement stops new problem notifications and escalation. Delivery is retried with bounded backoff.",
    fields: [
      {
        key: "name",
        label: "Rule name",
        help: "Display name of the notification routing rule.",
        required: true,
      },
      {
        key: "enabled",
        label: "Rule enabled",
        help: "Evaluate this rule when routing incident notifications. Turning it off does not cancel notifications already queued or being sent.",
        type: "boolean",
      },
      {
        key: "severities",
        label: "Severities",
        type: "list",
        help: "Match incident severity using comma-separated info, warning or critical. Empty matches all severities.",
      },
      {
        key: "classifications",
        label: "Correlation classifications",
        type: "list",
        help: "Comma-separated API codes, for example POSSIBLE_ENDPOINT_FAILURE. GUI labels display these codes with spaces. Empty matches all classifications.",
      },
      {
        key: "destinations",
        label: "Destination IDs",
        type: "list",
        required: true,
        help: "Destinations that receive matching notifications. Copy their IDs from Destinations and separate them with commas.",
      },
      {
        key: "cooldown_seconds",
        label: "Notification cooldown (seconds)",
        help: "Minimum spacing for problem notifications with changed evidence at the same rule, destination and escalation level, from 1 to 604800 seconds. Unchanged evidence is deduplicated separately.",
        type: "number",
        min: 1,
        max: 604800,
      },
      {
        key: "group_id",
        label: "Target group ID (optional)",
        help: "Match incidents for this exact target group ID. Copy the ID from Groups. Leave empty to accept any group.",
      },
      {
        key: "region",
        label: "Region (optional)",
        help: "Match the region recorded in incident evidence. Leave empty to accept any region.",
      },
      {
        key: "recovery",
        label: "Notify on recovery",
        help: "Queue a separate message when a matching incident is resolved. Endpoint deletion does not produce a recovery notification.",
        type: "boolean",
      },
      {
        key: "maintenance_ids",
        label: "Maintenance window IDs",
        help: "Comma-separated IDs copied from Maintenance. Matching windows defer notifications during their configured time range; they do not pause TCP checks.",
        type: "list",
      },
      {
        key: "labels",
        label: "Required endpoint labels",
        help: "JSON object of endpoint label key/value pairs that must all match incident evidence. An empty object imposes no label filter.",
        type: "json",
      },
      {
        key: "escalations",
        label: "Escalation steps",
        type: "json",
        help: 'Additional destination steps after an incident has been open for after_seconds. Use a JSON array, for example [{"after_seconds":900,"destinations":["destination-id"]}]. At most 5 steps; acknowledgement stops new escalation.',
      },
    ],
  },
  Destinations: {
    resource: "destinations",
    defaults: { kind: "webhook", smtp_port: 587, to: [] },
    description:
      "Credentials stay in controller environment variables named NRA_NOTIFY_*. Enter the variable name, never its secret value. SMTP requires STARTTLS.",
    fields: [
      {
        key: "name",
        label: "Destination name",
        help: "Display name of this notification destination.",
        required: true,
      },
      {
        key: "kind",
        label: "Channel",
        help: "Delivery adapter: generic webhook, Slack webhook, SMTP email or Telegram bot. The remaining channel-specific fields must satisfy that adapter requirements.",
        type: "select",
        options: ["webhook", "slack", "smtp", "telegram"].map((value) => ({
          value,
          label: value,
        })),
      },
      {
        key: "url",
        label: "Webhook URL / Telegram base URL",
        help: "HTTP(S) target for generic webhooks or a Telegram server root. Telegram defaults to https://api.telegram.org. Embedded credentials and query strings are rejected; secret webhook URLs use the environment-reference field.",
      },
      {
        key: "secret_env",
        label: "Credential environment variable",
        help: "Name of a controller environment variable in the NRA_NOTIFY_* namespace, not the secret value. Used for a webhook bearer token, SMTP password or Telegram bot token.",
      },
      {
        key: "url_env",
        label: "Secret webhook URL environment variable",
        help: "Required for Slack and also supported for secret generic webhook URLs. Store the whole URL in an NRA_NOTIFY_* environment variable, enter its name here and leave the URL field empty.",
      },
      {
        key: "smtp_host",
        label: "SMTP host",
        help: "Mail server hostname or IP address used for SMTP delivery. The server must support STARTTLS.",
      },
      {
        key: "smtp_port",
        label: "SMTP port",
        help: "SMTP TCP port, from 1 to 65535. Delivery requires STARTTLS rather than an unencrypted SMTP session.",
        type: "number",
        min: 1,
        max: 65535,
      },
      {
        key: "smtp_user",
        label: "SMTP username",
        help: "Username for SMTP authentication when the server requires it. Configure its password through the credential environment variable.",
      },
      {
        key: "from",
        label: "SMTP sender",
        help: "Sender email address used in SMTP notifications.",
      },
      {
        key: "to",
        label: "SMTP recipients",
        help: "Comma-separated recipient email addresses. SMTP destinations require 1 to 20 recipients.",
        type: "list",
      },
      {
        key: "chat_id",
        label: "Telegram chat ID",
        help: "Destination chat identifier accepted by the Telegram bot. The bot token comes from the credential environment variable.",
      },
    ],
  },
  Maintenance: {
    resource: "maintenance",
    defaults: {},
    description:
      "Attach maintenance windows to alert rules to suppress notifications during planned work.",
    fields: [
      {
        key: "name",
        label: "Window name",
        help: "Display name of a maintenance window that can be attached to notification rules.",
        required: true,
      },
      {
        key: "starts_at",
        label: "Start (your local time)",
        help: "Start of notification suppression in your browser local time. The local input is converted to UTC before saving. TCP monitoring continues.",
        type: "datetime-local",
        required: true,
      },
      {
        key: "ends_at",
        label: "End (your local time)",
        help: "End of the maintenance window in your browser local time. It must be later than the start; deferred notifications can be evaluated again afterwards.",
        type: "datetime-local",
        required: true,
      },
    ],
  },
};

function DeliveryHistory() {
  const [offset, setOffset] = useState(0);
  const resource = useResource<
    Page<{
      id: string;
      incident_id: string;
      destination_id: string;
      event: string;
      status: string;
      attempts: number;
      error: string;
      created_at: string;
      sent_at: string;
    }>
  >(`/deliveries?offset=${offset}`);
  return (
    <>
      <p className="muted">
        Durable delivery history, including retry and failure diagnostics.
      </p>
      <Feedback error={resource.error} loading={resource.loading} />
      <section className="panel table-scroll">
        <table>
          <thead>
            <tr>
              <th>Event / incident</th>
              <th>Destination</th>
              <th>Status</th>
              <th>Attempts</th>
              <th>Created</th>
              <th>Diagnostics</th>
            </tr>
          </thead>
          <tbody>
            {resource.data?.items.map((item) => (
              <tr key={item.id}>
                <td>
                  {item.event}
                  <small>
                    {item.incident_id?.slice(0, 8) ?? "Operator test"}
                  </small>
                </td>
                <td>
                  <code>{item.destination_id.slice(0, 8)}</code>
                </td>
                <td>
                  <Status value={item.status} />
                </td>
                <td>{item.attempts}</td>
                <td>
                  <Timestamp value={item.created_at} />
                </td>
                <td>{item.error || (item.sent_at ? "Delivered" : "—")}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {resource.data?.items.length === 0 && (
          <p className="empty">No notification deliveries yet.</p>
        )}
      </section>
      <Pagination
        total={resource.data?.total ?? 0}
        offset={offset}
        setOffset={setOffset}
      />
    </>
  );
}

export function Entities({
  page,
  writable,
}: {
  page: string;
  writable: boolean;
}) {
  if (page === "Delivery history") return <DeliveryHistory />;
  return <EntityList spec={specs[page]} writable={writable} />;
}

function EntityList({ spec, writable }: { spec: Spec; writable: boolean }) {
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState<Entity>();
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [deleting, setDeleting] = useState(false);
  const resource = useResource<Page<Entity>>(
    `/${spec.resource}?offset=${offset}`,
  );
  const eligible =
    resource.data?.items.filter(
      (entity) => !(spec.resource === "policies" && entity.id === "default"),
    ) ?? [];
  const selectedIDs = eligible
    .filter((entity) => selected.includes(entity.id))
    .map((entity) => entity.id);
  return (
    <>
      <div className="toolbar">
        <p className="muted">{spec.description}</p>
        {writable && (
          <button
            className="primary"
            onClick={() => setEditing({ id: "new", config: spec.defaults })}
          >
            Create
          </button>
        )}
      </div>
      {writable && (
        <div className="toolbar">
          <label className="check">
            <input
              type="checkbox"
              aria-label="Select all entries on this page"
              disabled={deleting || eligible.length === 0}
              checked={
                eligible.length > 0 && selectedIDs.length === eligible.length
              }
              onChange={(event) =>
                setSelected(
                  event.target.checked
                    ? eligible.map((entity) => entity.id)
                    : [],
                )
              }
            />
            Select this page
          </label>
          <button
            className="danger"
            disabled={deleting || selectedIDs.length === 0}
            onClick={async () => {
              if (
                !confirmBulkDeletion(
                  selectedIDs.length,
                  "configuration entries",
                )
              )
                return;
              setDeleting(true);
              setError("");
              try {
                await api(`/${spec.resource}/bulk-delete`, "POST", {
                  ids: selectedIDs,
                });
                setSelected([]);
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
        </div>
      )}
      <Feedback error={error || resource.error} loading={resource.loading} />
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      <section className="panel">
        <div className="entity-grid">
          {resource.data?.items.map((entity) => (
            <article className="entity-card" key={entity.id}>
              {writable && (
                <input
                  type="checkbox"
                  aria-label={`Select ${String(entity.config.name)}`}
                  disabled={
                    deleting ||
                    (spec.resource === "policies" && entity.id === "default")
                  }
                  checked={selectedIDs.includes(entity.id)}
                  onChange={(event) =>
                    setSelected(
                      event.target.checked
                        ? [...selected, entity.id]
                        : selected.filter((id) => id !== entity.id),
                    )
                  }
                />
              )}
              <h2>{String(entity.config.name)}</h2>
              <code className="entity-id">{entity.id}</code>
              <dl>
                {Object.entries(entity.config)
                  .filter(([key]) => key !== "name")
                  .map(([key, value]) => (
                    <div key={key}>
                      <dt>{key.replaceAll("_", " ")}</dt>
                      <dd>
                        {typeof value === "object"
                          ? JSON.stringify(value)
                          : String(value)}
                      </dd>
                    </div>
                  ))}
              </dl>
              {writable && (
                <div className="actions">
                  <button
                    disabled={deleting}
                    onClick={() => setEditing(entity)}
                  >
                    Edit
                  </button>
                  <button
                    disabled={
                      deleting ||
                      (spec.resource === "policies" && entity.id === "default")
                    }
                    onClick={async () => {
                      if (!confirm(`Delete ${String(entity.config.name)}?`))
                        return;
                      setDeleting(true);
                      setError("");
                      try {
                        await api(`/${spec.resource}/${entity.id}`, "DELETE");
                        setSelected((previous) =>
                          previous.filter((id) => id !== entity.id),
                        );
                        resource.refresh();
                      } catch (error) {
                        setError(String(error));
                      } finally {
                        setDeleting(false);
                      }
                    }}
                  >
                    Delete
                  </button>
                  {spec.resource === "destinations" && (
                    <button
                      onClick={async () => {
                        try {
                          await api(`/destinations/${entity.id}/test`, "POST");
                          setMessage(
                            "Test queued. Check Delivery history for the result.",
                          );
                        } catch (error) {
                          setError(String(error));
                        }
                      }}
                    >
                      Test notification
                    </button>
                  )}
                </div>
              )}
            </article>
          ))}
        </div>
        {resource.data?.items.length === 0 && (
          <p className="empty">No configuration entries yet.</p>
        )}
      </section>
      <Pagination
        total={resource.data?.total ?? 0}
        offset={offset}
        setOffset={(value) => {
          setOffset(value);
          setSelected([]);
        }}
      />
      {editing && (
        <Modal
          title={
            editing.id === "new" ? "Create configuration" : "Edit configuration"
          }
          close={() => setEditing(undefined)}
        >
          <ConfigForm
            fields={spec.fields}
            initial={editing.config}
            save={async (value) => {
              await api(`/${spec.resource}/${editing.id}`, "PUT", value);
              setEditing(undefined);
              resource.refresh();
            }}
          />
        </Modal>
      )}
    </>
  );
}
