export interface Page<T> {
  items: T[];
  total: number;
  limit: number;
  offset: number;
}

export interface Operator {
  id: string;
  username: string;
  role: "admin" | "operator" | "viewer";
  disabled: boolean;
}

export interface Session {
  operator: Operator;
  csrf_token: string;
}

export interface Endpoint {
  id: string;
  name: string;
  host: string;
  port: number;
  group_id: string;
  policy_id: string;
  enabled: boolean;
  labels: Record<string, string>;
  state: string;
  reason: string;
  updated_at: string;
}

export interface Observation {
  task_id: string;
  agent_id: string;
  endpoint_id: string;
  region: string;
  network: string;
  class: string;
  latency_ms: number;
  scheduled_at: string;
  completed_at: string;
  agent_healthy: boolean;
}

export interface Agent {
  id: string;
  name: string;
  region: string;
  network: string;
  labels: Record<string, string>;
  capabilities: string[];
  last_seen: string;
  online: boolean;
  enabled: boolean;
  capacity: number;
  workload: number;
  last_error: string;
}

export interface Incident {
  id: string;
  title: string;
  classification: string;
  severity: string;
  status: string;
  evidence_version: number;
  opened_at: string;
  updated_at: string;
  evidence: {
    affected_endpoint_count: number;
    endpoint_ids: string[];
    agent_ids: string[];
    observations: Observation[];
    facts: string[];
    contradictions: string[];
    region: string;
  };
}

export interface Analysis {
  id: string;
  status: string;
  provider: string;
  model: string;
  evidence_version: number;
  created_at: string;
  error: string;
  input_tokens: number;
  output_tokens: number;
  estimated_cost: number;
  output: null | {
    summary: string;
    hypotheses: {
      description: string;
      confidence: string;
      supporting_evidence: string[];
      contradicting_evidence: string[];
    }[];
    diagnostic_actions: string[];
    remediation_actions: string[];
    additional_measurements: string[];
    insufficient_evidence: boolean;
  };
}

let csrf = "";

export async function api<T>(
  path: string,
  method = "GET",
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetch(`/api/v1${path}`, {
    method,
    credentials: "same-origin",
    signal,
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const value = await response.json();
  if (!response.ok) {
    throw new Error(
      value.error?.message ?? `Request failed (${response.status})`,
    );
  }
  if (typeof value.csrf_token === "string") csrf = value.csrf_token;
  return value as T;
}
