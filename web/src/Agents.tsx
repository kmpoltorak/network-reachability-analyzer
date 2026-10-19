import { useState } from "react";
import { api, type Agent, type Page } from "./api";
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

const fields: Field[] = [
  {
    key: "name",
    label: "Agent name",
    help: "Display name used in agent lists and heartbeat incidents. It does not change the host operating-system name.",
    required: true,
  },
  {
    key: "region",
    label: "Region",
    help: "Location label used to compare observations and describe agent failures. Choose labels that reflect the actual monitoring locations.",
    required: true,
  },
  {
    key: "network",
    label: "Network failure domain",
    help: "Network label combined with the region when correlating shared failures. Agents that share the same network path should use the same failure-domain label.",
    required: true,
  },
  {
    key: "capacity",
    label: "Maximum concurrent checks",
    help: "Controller assignment capacity for this agent, from 1 to 512. Set it to match the agent worker capacity and the host resources.",
    type: "number",
    min: 1,
    max: 512,
    required: true,
  },
  {
    key: "labels",
    label: "Agent labels",
    type: "json",
    help: "Policies select agents by these labels.",
  },
  {
    key: "capabilities",
    label: "Capabilities",
    help: "Comma-separated capability labels, for example tcp. These describe the agent; they do not install additional check types.",
    type: "list",
  },
];

function Tasks({ agent, close }: { agent: Agent; close: () => void }) {
  const resource = useResource<{
    items: {
      id: string;
      endpoint_id: string;
      state: string;
      scheduled_at: string;
      attempts: number;
    }[];
  }>(`/agents/${agent.id}/tasks`);
  return (
    <Modal title={`${agent.name}: assignments`} close={close}>
      <Feedback error={resource.error} loading={resource.loading} />
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th>Task</th>
              <th>Endpoint</th>
              <th>State</th>
              <th>Scheduled</th>
              <th>Retries</th>
            </tr>
          </thead>
          <tbody>
            {resource.data?.items.map((task) => (
              <tr key={task.id}>
                <td>
                  <code>{task.id.slice(0, 8)}</code>
                </td>
                <td>
                  <code>{task.endpoint_id.slice(0, 8)}</code>
                </td>
                <td>
                  <Status value={task.state} />
                </td>
                <td>
                  <Timestamp value={task.scheduled_at} />
                </td>
                <td>{task.attempts}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!resource.data?.items.length && (
        <p className="empty">No assignments yet.</p>
      )}
    </Modal>
  );
}

export function Agents({ admin }: { admin: boolean }) {
  const [offset, setOffset] = useState(0);
  const resource = useResource<Page<Agent>>(`/agents?offset=${offset}`);
  const [provision, setProvision] = useState(false);
  const [credential, setCredential] = useState<{
    token: string;
    title: string;
  }>();
  const [detail, setDetail] = useState<Agent>();
  const [error, setError] = useState("");
  return (
    <>
      <div className="toolbar">
        <p className="muted">
          Outbound-only agents. No inbound ports or database access.
        </p>
        {admin && (
          <button className="primary" onClick={() => setProvision(true)}>
            Provision agent
          </button>
        )}
      </div>
      <Feedback error={error || resource.error} loading={resource.loading} />
      <section className="panel table-scroll">
        <table>
          <thead>
            <tr>
              <th>Agent</th>
              <th>Health</th>
              <th>Location</th>
              <th>Workload</th>
              <th>Last heartbeat</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {resource.data?.items.map((agent) => (
              <tr key={agent.id}>
                <td>
                  <strong>{agent.name}</strong>
                  <small>
                    <code>{agent.id.slice(0, 8)}</code> ·{" "}
                    {agent.capabilities?.join(", ")}
                  </small>
                  {agent.last_error && (
                    <small className="danger">{agent.last_error}</small>
                  )}
                </td>
                <td>
                  <Status
                    value={
                      !agent.enabled
                        ? "DISABLED"
                        : agent.online
                          ? "ONLINE"
                          : "OFFLINE"
                    }
                  />
                </td>
                <td>
                  {agent.region}
                  <small>{agent.network}</small>
                </td>
                <td>
                  {agent.workload} reserved / {agent.capacity} concurrent
                </td>
                <td>
                  <Timestamp value={agent.last_seen} />
                </td>
                <td>
                  <div className="actions">
                    <button onClick={() => setDetail(agent)}>Tasks</button>
                    {admin && (
                      <>
                        <button
                          onClick={async () => {
                            try {
                              await api(`/agents/${agent.id}`, "PUT", {
                                enabled: !agent.enabled,
                              });
                              resource.refresh();
                            } catch (error) {
                              setError(String(error));
                            }
                          }}
                        >
                          {agent.enabled ? "Disable" : "Enable"}
                        </button>
                        <button
                          onClick={async () => {
                            if (
                              !confirm(
                                `Rotate ${agent.name}'s credential? The old credential stops working immediately.`,
                              )
                            )
                              return;
                            try {
                              const result = await api<{ token: string }>(
                                `/agents/${agent.id}/rotate`,
                                "POST",
                              );
                              setCredential({
                                token: result.token,
                                title: "New agent credential",
                              });
                            } catch (error) {
                              setError(String(error));
                            }
                          }}
                        >
                          Rotate credential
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
            No agents registered. Provision an agent, then start it on a
            monitored network.
          </p>
        )}
      </section>
      <Pagination
        total={resource.data?.total ?? 0}
        offset={offset}
        setOffset={setOffset}
      />
      {provision && (
        <Modal title="Provision agent" close={() => setProvision(false)}>
          <p className="muted">
            The one-use provisioning token expires after one hour. Location and
            capacity are set by the administrator.
          </p>
          <ConfigForm
            fields={fields}
            initial={{ capacity: 32, labels: {}, capabilities: ["tcp"] }}
            label="Create provisioning token"
            save={async (values) => {
              const result = await api<{ provision_token: string }>(
                "/agents/provision",
                "POST",
                values,
              );
              setProvision(false);
              setCredential({
                token: result.provision_token,
                title: "One-use provisioning token",
              });
            }}
          />
        </Modal>
      )}
      {credential && (
        <Modal title={credential.title} close={() => setCredential(undefined)}>
          <p>Copy this token now. It cannot be retrieved later.</p>
          <textarea
            aria-label="New agent token"
            readOnly
            value={credential.token}
            rows={3}
          />
          <p className="muted">
            Provisioning: supply NRA_PROVISION_TOKEN for the first start.
            Rotation: replace the token in the private agent state file while
            the service is stopped. See the Linux installation instructions.
          </p>
        </Modal>
      )}
      {detail && <Tasks agent={detail} close={() => setDetail(undefined)} />}
    </>
  );
}
