import { useState } from "react";
import { api, type Operator, type Page } from "./api";
import {
  ConfigForm,
  Feedback,
  Help,
  Modal,
  useResource,
  type Field,
} from "./components";
import { aiFields, controllerFields, settingsFields } from "./configuration";

const operatorFields: Field[] = [
  {
    key: "username",
    label: "Username",
    help: "Login name for this operator account. Saving account changes resets its sessions.",
    required: true,
  },
  {
    key: "role",
    label: "Role",
    help: "Viewer can read monitoring data; operator can manage inventory and incident actions; administrator can also manage accounts, alert configuration and delete resolved incidents.",
    type: "select",
    options: ["viewer", "operator", "admin"].map((value) => ({
      value,
      label: value,
    })),
  },
  {
    key: "password",
    label: "New password (12–72 bytes)",
    help: "New account password, from 12 to 72 bytes. Saving resets existing sessions for this account; it does not change an agent credential.",
    type: "password",
    required: true,
  },
  {
    key: "disabled",
    label: "Account disabled",
    help: "Prevent this operator from signing in and reset its existing sessions when saved. The active administrator cannot disable or demote itself.",
    type: "boolean",
  },
];

export function Settings({ admin }: { admin: boolean }) {
  return admin ? (
    <AdminSettings />
  ) : (
    <section className="panel">
      <p>Settings require the administrator role.</p>
    </section>
  );
}

function AdminSettings() {
  const settings = useResource<Record<string, unknown>>("/settings", false);
  const operators = useResource<Page<Operator>>("/operators", false);
  const [editing, setEditing] = useState<Partial<Operator>>();
  const [configuring, setConfiguring] = useState(false);
  const [message, setMessage] = useState("");
  return (
    <>
      <Feedback
        error={settings.error || operators.error}
        loading={settings.loading}
      />
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      <section className="panel">
        <div className="toolbar">
          <h2>Controller settings</h2>
          <button
            onClick={() => setConfiguring(true)}
            disabled={!settings.data}
          >
            Edit settings
          </button>
        </div>
        <p className="muted">
          Changes are saved in PostgreSQL and applied when controllers restart.
          Environment variables override saved values. Secrets are configured
          only in the environment.
        </p>
        <dl className="settings-list">
          {settings.data &&
            controllerFields.map((field) => (
              <div key={field.key}>
                <dt className="field-heading">
                  {field.label}
                  <Help
                    label={field.label}
                    text={field.help}
                    id={`summary-${field.key}-help`}
                  />
                </dt>
                <dd>{String(settings.data?.[field.key])}</dd>
              </div>
            ))}
        </dl>
        <h3>AI provider</h3>
        <p className="muted">
          Set NRA_LLM_API_KEY on the controller. Compatible APIs use a base URL
          ending in /v1; Ollama uses its server root. No model is selected
          automatically.
        </p>
        <dl className="settings-list">
          {aiFields.map((field) => (
            <div key={field.key}>
              <dt className="field-heading">
                {field.label}
                <Help
                  label={field.label}
                  text={field.help}
                  id={`summary-llm-${field.key}-help`}
                />
              </dt>
              <dd>
                {String(
                  (settings.data?.llm as Record<string, unknown> | undefined)?.[
                    field.key
                  ] ?? "",
                )}
              </dd>
            </div>
          ))}
        </dl>
        <h3>Remote Linux agents</h3>
        <p>
          Provision an agent in Agents, install its binary and systemd unit, and
          store the provisioning token in its private environment file. The
          README contains installation and upgrade commands.
        </p>
        <h3>Security</h3>
        <p>
          Operator sessions use HTTP-only cookies and CSRF tokens. Agents have
          separate credentials. Admins manage accounts and notification
          destinations; operators manage inventory and incidents; viewers can
          read monitoring data.
        </p>
      </section>
      <section className="panel">
        <div className="toolbar">
          <h2>Operator accounts</h2>
          <button
            onClick={() => setEditing({ role: "viewer", disabled: false })}
          >
            Add operator
          </button>
        </div>
        {operators.data?.items.map((operator) => (
          <div className="operator" key={operator.id}>
            <strong>{operator.username}</strong>
            <span>
              {operator.role} · {operator.disabled ? "disabled" : "enabled"}
            </span>
            <button onClick={() => setEditing(operator)}>
              Edit / reset password
            </button>
          </div>
        ))}
      </section>
      {editing && (
        <Modal title="Operator account" close={() => setEditing(undefined)}>
          <p className="muted">
            Saving resets this account's sessions. Your current administrator
            account cannot disable or demote itself.
          </p>
          <ConfigForm
            fields={operatorFields}
            initial={{ ...editing }}
            save={async (value) => {
              await api(`/operators/${editing.id ?? "new"}`, "PUT", value);
              setEditing(undefined);
              operators.refresh();
            }}
          />
        </Modal>
      )}
      {configuring && settings.data && (
        <Modal
          title="Controller configuration"
          close={() => setConfiguring(false)}
        >
          <p>
            These settings take effect after a controller restart. Secret values
            are never accepted here.
          </p>
          <ConfigForm
            fields={settingsFields}
            initial={{
              ...settings.data,
              ...Object.fromEntries(
                Object.entries(
                  settings.data.llm as Record<string, unknown>,
                ).map(([key, value]) => [`llm.${key}`, value]),
              ),
            }}
            label="Save for next restart"
            save={async (value) => {
              const llm = {
                ...(settings.data?.llm as Record<string, unknown>),
              };
              const config: Record<string, unknown> = { ...settings.data, llm };
              // Form keys are flat; the settings API keeps AI values under llm.
              for (const [key, entry] of Object.entries(value)) {
                if (key.startsWith("llm.")) llm[key.slice(4)] = entry;
                else config[key] = entry;
              }
              await api("/settings", "PUT", config);
              setConfiguring(false);
              setMessage(
                "Settings saved. Restart every controller to apply them. Environment overrides still take precedence.",
              );
            }}
          />
        </Modal>
      )}
    </>
  );
}
