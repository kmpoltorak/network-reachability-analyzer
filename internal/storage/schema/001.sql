CREATE TABLE IF NOT EXISTS operators (
 id text PRIMARY KEY, username text NOT NULL UNIQUE, password_hash text NOT NULL,
 role text NOT NULL CHECK(role IN ('admin','operator','viewer')), disabled boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS sessions (
 token_hash text PRIMARY KEY, operator_id text NOT NULL REFERENCES operators(id) ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS login_attempts (key text PRIMARY KEY, count integer NOT NULL, since timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS groups (id text PRIMARY KEY, config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS policies (id text PRIMARY KEY, config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS agents (
 id text PRIMARY KEY, config jsonb NOT NULL, last_seen timestamptz NOT NULL DEFAULT now(),
 enabled boolean NOT NULL DEFAULT true, last_error text NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS agent_credentials (
 token_hash text PRIMARY KEY, agent_id text NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS provision_tokens (
 token_hash text PRIMARY KEY, expires_at timestamptz NOT NULL, config jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS endpoints (
 id text PRIMARY KEY, host text NOT NULL, port integer NOT NULL CHECK(port BETWEEN 1 AND 65535),
 group_id text REFERENCES groups(id) ON DELETE RESTRICT,
 policy_id text NOT NULL REFERENCES policies(id) ON DELETE RESTRICT,
 config jsonb NOT NULL, enabled boolean NOT NULL DEFAULT true,
 next_due timestamptz NOT NULL DEFAULT now(), UNIQUE(host,port)
);
CREATE INDEX IF NOT EXISTS endpoint_due ON endpoints(next_due,id) WHERE enabled;
CREATE INDEX IF NOT EXISTS endpoint_group ON endpoints(group_id);
CREATE TABLE IF NOT EXISTS assignments (
 id text PRIMARY KEY, endpoint_id text NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 scheduled_at timestamptz NOT NULL, slot integer NOT NULL, agent_id text REFERENCES agents(id) ON DELETE SET NULL,
 state text NOT NULL CHECK(state IN ('queued','leased','done','expired')),
 lease_token text, lease_until timestamptz, deadline timestamptz NOT NULL,
 attempts integer NOT NULL DEFAULT 0, timeout_ms integer NOT NULL,
 UNIQUE(endpoint_id,scheduled_at,slot)
);
CREATE INDEX IF NOT EXISTS assignment_acquire ON assignments(agent_id,scheduled_at) WHERE state='queued';
CREATE INDEX IF NOT EXISTS assignment_lease ON assignments(lease_until) WHERE state='leased';
CREATE INDEX IF NOT EXISTS assignment_active_endpoint ON assignments(endpoint_id) WHERE state IN ('queued','leased');
CREATE INDEX IF NOT EXISTS assignment_active_agent ON assignments(agent_id,state) WHERE state IN ('queued','leased');
CREATE TABLE IF NOT EXISTS latest_results (
 endpoint_id text NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 agent_id text NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
 task_id text NOT NULL, scheduled_at timestamptz NOT NULL, received_at timestamptz NOT NULL DEFAULT now(),
 result jsonb NOT NULL, PRIMARY KEY(endpoint_id,agent_id)
);
CREATE INDEX IF NOT EXISTS results_received ON latest_results(received_at);
CREATE TABLE IF NOT EXISTS endpoint_state (
 endpoint_id text PRIMARY KEY REFERENCES endpoints(id) ON DELETE CASCADE,
 state text NOT NULL CHECK(state IN ('UP','DOWN','PARTIAL','UNKNOWN')),
 reason text NOT NULL, detail jsonb NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS transitions (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, endpoint_id text NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 previous text NOT NULL, state text NOT NULL, reason text NOT NULL, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS transitions_endpoint ON transitions(endpoint_id,at DESC);
CREATE TABLE IF NOT EXISTS raw_results (task_id text PRIMARY KEY, result jsonb NOT NULL, received_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS raw_retention ON raw_results(received_at);
CREATE TABLE IF NOT EXISTS incidents (
 id text PRIMARY KEY, fingerprint text NOT NULL UNIQUE, classification text NOT NULL,
 title text NOT NULL, severity text NOT NULL CHECK(severity IN ('info','warning','critical')),
 status text NOT NULL CHECK(status IN ('OPEN','ACKNOWLEDGED','RESOLVED')),
 evidence jsonb NOT NULL, evidence_version integer NOT NULL DEFAULT 1,
 opened_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 alert_evaluated_at timestamptz NOT NULL DEFAULT 'epoch', ai_evaluated_at timestamptz NOT NULL DEFAULT 'epoch',
 resolved_at timestamptz, manual_resolution boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS incident_active ON incidents(updated_at DESC);
CREATE INDEX IF NOT EXISTS incident_alert_fairness ON incidents(alert_evaluated_at);
CREATE INDEX IF NOT EXISTS incident_ai_fairness ON incidents(ai_evaluated_at);
CREATE INDEX IF NOT EXISTS state_refresh ON endpoint_state(updated_at);
CREATE TABLE IF NOT EXISTS incident_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, incident_id text NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
 kind text NOT NULL, note text NOT NULL, actor text NOT NULL, evidence jsonb,
 at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS incident_timeline ON incident_events(incident_id,at);
CREATE TABLE IF NOT EXISTS analyses (
 id text PRIMARY KEY, incident_id text NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
 evidence_version integer NOT NULL, status text NOT NULL CHECK(status IN ('queued','processing','done','failed')),
 provider text NOT NULL, model text NOT NULL, evidence jsonb NOT NULL,
 output jsonb, error text NOT NULL DEFAULT '', input_tokens integer NOT NULL DEFAULT 0,
 output_tokens integer NOT NULL DEFAULT 0, estimated_cost double precision NOT NULL DEFAULT 0,
 attempts integer NOT NULL DEFAULT 0, run_after timestamptz NOT NULL DEFAULT now(),
 lease_until timestamptz, created_at timestamptz NOT NULL DEFAULT now(), completed_at timestamptz
);
CREATE INDEX IF NOT EXISTS analysis_queue ON analyses(run_after) WHERE status IN ('queued','processing');
CREATE UNIQUE INDEX IF NOT EXISTS analysis_active_version ON analyses(incident_id,evidence_version) WHERE status IN ('queued','processing');
CREATE TABLE IF NOT EXISTS llm_daily (
 day date PRIMARY KEY, requests integer NOT NULL DEFAULT 0,
 reserved_tokens bigint NOT NULL DEFAULT 0, estimated_cost double precision NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS destinations (id text PRIMARY KEY, config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS alert_rules (id text PRIMARY KEY, config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS maintenance (id text PRIMARY KEY, config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS deliveries (
 id text PRIMARY KEY, incident_id text REFERENCES incidents(id) ON DELETE CASCADE,
 rule_id text REFERENCES alert_rules(id) ON DELETE SET NULL,
 destination_id text NOT NULL REFERENCES destinations(id) ON DELETE CASCADE,
 event text NOT NULL, generation integer NOT NULL, level integer NOT NULL DEFAULT 0,
 status text NOT NULL CHECK(status IN ('queued','processing','sent','failed','suppressed')),
 payload jsonb NOT NULL, attempts integer NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '',
 run_after timestamptz NOT NULL DEFAULT now(), lease_until timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz,
 UNIQUE(incident_id,rule_id,destination_id,event,generation,level)
);
CREATE INDEX IF NOT EXISTS delivery_queue ON deliveries(run_after) WHERE status IN ('queued','processing');
CREATE TABLE IF NOT EXISTS system_stats (name text PRIMARY KEY, value bigint NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS controller_settings (id boolean PRIMARY KEY DEFAULT true CHECK(id), config jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS metric_samples (
 bucket timestamptz PRIMARY KEY, checks bigint NOT NULL, successes bigint NOT NULL,
 latency_us bigint NOT NULL
);
