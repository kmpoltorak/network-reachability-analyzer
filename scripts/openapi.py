#!/usr/bin/env python3
"""Regenerate the versioned API contract from explicit route metadata."""

import json
from pathlib import Path


def schema(properties, required=()):
    return {"type": "object", "properties": properties, "required": list(required), "additionalProperties": False}


text = {"type": "string"}
integer = {"type": "integer"}
boolean = {"type": "boolean"}
strings = {"type": "array", "items": text}
labels = {"type": "object", "additionalProperties": text}
models = {
    "Endpoint": schema({
        "id": text, "name": text, "host": text, "port": {"type": "integer", "minimum": 1, "maximum": 65535},
        "group_id": text, "policy_id": text, "labels": labels, "enabled": boolean,
        "state": {"type": "string", "enum": ["UP", "DOWN", "PARTIAL", "UNKNOWN"]},
        "reason": text, "updated_at": {"type": "string", "format": "date-time"},
    }, ["host", "port"]),
    "Policy": schema({
        "name": text, "mode": {"type": "string", "enum": ["sharded", "replicated"]},
        "interval_seconds": integer, "timeout_ms": integer, "replicas": integer, "quorum": integer,
        "freshness_seconds": integer, "selector": labels,
    }, ["mode", "interval_seconds", "timeout_ms", "replicas", "quorum", "freshness_seconds"]),
    "Group": schema({"name": text, "labels": labels}, ["name"]),
    "Agent": schema({
        "id": text, "name": text, "region": text, "network": text, "labels": labels,
        "capacity": {"type": "integer", "minimum": 1, "maximum": 512}, "capabilities": strings,
        "enabled": boolean, "online": boolean, "last_seen": text, "workload": integer, "last_error": text,
    }, ["name", "region", "capacity"]),
    "Import": schema({"format": {"type": "string", "enum": ["text", "csv", "yaml", "cartesian"]},
        "data": text, "hosts": text, "ports": text, "cartesian": boolean, "group_id": text, "policy_id": text}, ["format"]),
    "Result": schema({
        "task_id": text, "endpoint_id": text, "agent_id": text, "lease_token": text,
        "scheduled_at": text, "started_at": text, "completed_at": text,
        "duration_ms": {"type": "number"}, "latency_ms": {"type": "number"},
        "class": {"type": "string", "enum": ["SUCCESS", "DNS_ERROR", "CONNECTION_REFUSED", "TIMEOUT", "NETWORK_UNREACHABLE", "HOST_UNREACHABLE", "CONNECTION_RESET", "OTHER_ERROR"]},
        "diagnostic": text,
    }, ["task_id", "endpoint_id", "agent_id", "lease_token", "scheduled_at", "started_at", "completed_at", "class"]),
    "Destination": schema({
        "name": text, "kind": {"type": "string", "enum": ["webhook", "slack", "smtp", "telegram"]},
        "url": text, "url_env": text, "secret_env": text, "smtp_host": text, "smtp_port": integer,
        "smtp_user": text, "from": text, "to": strings, "chat_id": text,
    }, ["name", "kind"]),
    "AlertRule": schema({
        "name": text, "enabled": boolean, "severities": strings, "classifications": strings,
        "labels": labels, "group_id": text, "region": text, "destinations": strings,
        "cooldown_seconds": integer, "recovery": boolean, "maintenance_ids": strings,
        "escalations": {"type": "array", "items": schema({"after_seconds": integer, "destinations": strings})},
    }, ["name", "destinations", "cooldown_seconds"]),
    "Maintenance": schema({"name": text, "starts_at": text, "ends_at": text}, ["name", "starts_at", "ends_at"]),
}

routes = [
    ("POST", "/auth/login", "Sign in", schema({"username": text, "password": text}, ["username", "password"]), "public"),
    ("GET", "/auth/me", "Current operator and CSRF token", None, "viewer"),
    ("POST", "/auth/logout", "End the current session", None, "viewer"),
    ("GET", "/operators", "List operator accounts", None, "admin"),
    ("PUT", "/operators/{id}", "Create or reset an operator (id=new creates)", schema({"username": text, "password": text, "role": text, "disabled": boolean}), "admin"),
    ("GET", "/settings", "Get effective settings with secrets omitted", None, "admin"),
    ("PUT", "/settings", "Save non-secret settings for the next restart", {"type": "object"}, "admin"),
    ("GET", "/version", "Version information", None, "viewer"),
    ("GET", "/dashboard", "Aggregated dashboard and time buckets", None, "viewer"),
    ("GET", "/endpoints", "Search, filter, sort and page endpoints", None, "viewer"),
    ("POST", "/endpoints", "Create endpoint", "Endpoint", "operator"),
    ("GET", "/endpoints/{id}", "Endpoint state and aggregation reason", None, "viewer"),
    ("PUT", "/endpoints/{id}", "Replace endpoint configuration", "Endpoint", "operator"),
    ("DELETE", "/endpoints/{id}", "Delete endpoint and resolve its endpoint incident", None, "operator"),
    ("POST", "/endpoints/bulk", "Bulk enable, disable or delete; deletion resolves endpoint incidents", schema({"ids": strings, "action": text}), "operator"),
    ("GET", "/endpoints/{id}/observations", "Latest per-agent observations", None, "viewer"),
    ("GET", "/endpoints/{id}/history", "Paginated state transitions", None, "viewer"),
    ("POST", "/import/preview", "Validate and deduplicate without writing", "Import", "operator"),
    ("POST", "/import/apply", "Apply an entirely valid import atomically", "Import", "operator"),
    ("GET", "/agents", "List agent identities, health and workload", None, "viewer"),
    ("POST", "/agents/provision", "Create a one-use provisioning token", "Agent", "admin"),
    ("PUT", "/agents/{id}", "Enable or disable an agent", schema({"enabled": boolean}), "admin"),
    ("POST", "/agents/{id}/rotate", "Revoke old credentials and return a new token once", None, "admin"),
    ("GET", "/agents/{id}/tasks", "Recent assignments without lease tokens", None, "viewer"),
    ("POST", "/agent/register", "Consume a provisioning token", schema({"token": text}), "public"),
    ("POST", "/agent/heartbeat", "Record authenticated agent health", schema({"last_error": text}), "agent"),
    ("POST", "/agent/tasks", "Acquire bounded expiring task leases", schema({"limit": integer}), "agent"),
    ("POST", "/agent/results", "Idempotently ingest 1..512 results, independent of scheduler batch size; 409 fences expired leases", schema({"results": {"type": "array", "minItems": 1, "maxItems": 512, "items": {"$ref": "#/components/schemas/Result"}}}), "agent"),
    ("GET", "/incidents", "Search and page incident history", None, "viewer"),
    ("GET", "/incidents/{id}", "Incident details and supporting evidence", None, "viewer"),
    ("DELETE", "/incidents/{id}", "Permanently delete a RESOLVED incident and its timeline, analyses and deliveries; 409 if active", None, "admin"),
    ("POST", "/incidents/bulk-delete", "Atomically delete 1..1000 selected RESOLVED incidents; 404 if any missing, 409 if any active", schema({"ids": {"type": "array", "items": text, "minItems": 1, "maxItems": 1000}}, ["ids"]), "admin"),
    ("GET", "/incidents/{id}/timeline", "Paginated evidence and operator timeline", None, "viewer"),
    ("POST", "/incidents/{id}/actions", "Acknowledge, note, resolve or reopen", schema({"action": text, "note": text}), "operator"),
    ("GET", "/incidents/{id}/analyses", "Paginated advisory analysis history", None, "viewer"),
    ("POST", "/incidents/{id}/analyses", "Queue analysis with cooldown and budget limits", None, "operator"),
    ("GET", "/deliveries", "Paginated durable alert delivery history", None, "viewer"),
    ("POST", "/destinations/{id}/test", "Queue a test notification", None, "admin"),
]

for resource, model, role in [("groups", "Group", "operator"), ("policies", "Policy", "operator"),
        ("destinations", "Destination", "admin"), ("alert_rules", "AlertRule", "admin"), ("maintenance", "Maintenance", "admin")]:
    routes.extend([
        ("GET", "/" + resource, "List " + resource, None, "viewer"),
        ("PUT", "/" + resource + "/{id}", "Save " + resource + " (id=new creates)", model, role),
        ("DELETE", "/" + resource + "/{id}", "Delete " + resource, None, role),
        ("POST", "/" + resource + "/bulk-delete", "Atomically delete 1..1000 selected " + resource + "; missing entries or blocking dependencies reject the batch", schema({"ids": {"type": "array", "items": text, "minItems": 1, "maxItems": 1000}}, ["ids"]), role),
    ])

paths = {}
for method, suffix, summary, body, role in routes:
    path = "/api/v1" + suffix
    operation = {
        "summary": summary, "description": "Required role: " + role,
        "security": [] if role == "public" else [{"agentToken" if role == "agent" else "operatorSession": []}],
        "responses": {
            "200": {"description": "Successful operation; JSON object or paginated collection"},
            "400": {"description": "Invalid input"}, "401": {"description": "Authentication required"},
            "403": {"description": "Role or CSRF check failed"}, "404": {"description": "Record not found"},
            "409": {"description": "Conflict, dependency in use or fenced lease"},
            "429": {"description": "Rate limit, analysis cooldown or queue limit"},
            "500": {"description": "Operation failed; details are not exposed"},
        },
    }
    parameters = []
    if "{id}" in suffix:
        parameters.append({"name": "id", "in": "path", "required": True, "schema": text})
    if method == "GET" and not suffix.endswith(("/me", "/settings", "/version", "/dashboard")):
        parameters += [{"name": name, "in": "query", "schema": integer} for name in ("limit", "offset")]
    if suffix == "/endpoints" and method == "GET":
        parameters += [{"name": name, "in": "query", "schema": text} for name in ("search", "state", "group", "sort", "direction")]
    if suffix == "/incidents" and method == "GET":
        parameters += [{"name": name, "in": "query", "schema": text} for name in ("search", "status")]
    if method != "GET" and role not in ("agent", "public"):
        parameters.append({"name": "X-CSRF-Token", "in": "header", "required": True, "schema": text})
    operation["parameters"] = parameters
    if body:
        body_schema = {"$ref": "#/components/schemas/" + body} if isinstance(body, str) else body
        operation["requestBody"] = {"required": True, "content": {"application/json": {"schema": body_schema}}}
        operation["responses"]["415"] = {"description": "Content-Type must be application/json"}
    if method == "POST" and suffix == "/import/apply":
        operation["responses"]["422"] = {"description": "Import preview contains validation errors; nothing was applied"}
    if method == "POST" and suffix.endswith("/analyses"):
        operation["responses"]["503"] = {"description": "AI analysis is disabled"}
    if method == "POST" and suffix in ("/import/apply", "/agents/provision", "/agent/register"):
        operation["responses"]["201"] = {"description": "Created"}
    if method == "POST" and (suffix.endswith("/analyses") or suffix.endswith("/test")):
        operation["responses"]["202"] = {"description": "Queued"}
    paths.setdefault(path, {})[method.lower()] = operation

paths["/healthz"] = {
    "get": {
        "summary": "Process liveness",
        "responses": {"200": {"description": "Process is running"}},
    }
}
paths["/readyz"] = {
    "get": {
        "summary": "Database readiness",
        "responses": {
            "200": {"description": "Database is reachable"},
            "503": {"description": "Database is unavailable"},
        },
    }
}
paths["/metrics"] = {
    "get": {
        "summary": "Prometheus metrics",
        "security": [{"operatorSession": []}, {"metricsToken": []}],
        "responses": {
            "200": {"description": "Prometheus exposition", "content": {"text/plain": {"schema": text}}},
            "401": {"description": "An operator session or NRA_METRICS_TOKEN bearer is required"},
            "500": {"description": "Metrics could not be collected"},
        },
    },
}

document = {
    "openapi": "3.1.0", "info": {"title": "Network Reachability Analyzer", "version": "1.0.0"},
    "paths": paths,
    "components": {
        "securitySchemes": {
            "operatorSession": {"type": "apiKey", "in": "cookie", "name": "nra_session"},
            "agentToken": {"type": "http", "scheme": "bearer"},
            "metricsToken": {"type": "http", "scheme": "bearer", "description": "Dedicated NRA_METRICS_TOKEN; at least 32 bytes"},
        },
        "schemas": models,
    },
}
destination = Path(__file__).resolve().parents[1] / "docs" / "openapi.json"
destination.write_text(json.dumps(document, indent=2) + "\n")
