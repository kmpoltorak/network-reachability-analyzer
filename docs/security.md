# Security and deployment assumptions

The controller is a privileged network monitoring control plane. Only authorized
operators may configure targets; agents execute the inventory they are assigned.
Deployment administrators are responsible for monitoring only authorized networks.

## Operator and agent boundaries

Local passwords use bcrypt cost 12. Bootstrap credentials come from environment
variables and create an account only if its username does not exist. Session
tokens are opaque random values, stored hashed in PostgreSQL, with an eight-hour
expiry. Cookies are HTTP-only and SameSite Strict. Secure cookies are enabled by
default. Mutations require the session-specific `X-CSRF-Token` returned at login
and by `/auth/me`. Login attempts are limited per direct client address.

Viewers read monitoring data. Operators manage inventory and incident actions.
Admins manage operator accounts, provisioning, credential rotation, destinations,
alert rules and controller settings. Changing an account password invalidates its
sessions. The active administrator cannot disable or demote itself.

Provisioning tokens expire after one hour and are consumed atomically. Agent
credentials are separate from operator sessions and stored hashed. Disabling an
agent blocks its API access; rotating its token revokes the previous token.
Agents cannot create targets or choose their own identity/labels through the API.

An agent state file contains its identity, credential and bounded pending results.
It must have mode 0600. Atomic replacement and fsync preserve state across
restarts. Long controller outages can outlive task leases; fenced results are
discarded so the agent can resume with current assignments.

## Network exposure

Use HTTPS between remote agents and the controller. The agent refuses plain HTTP
unless explicitly configured for a trusted development network. TLS certificates
are verified using the operating system trust store; there is no insecure-skip
option. The controller can serve TLS directly or sit behind a trusted reverse
proxy. Do not expose PostgreSQL to agents or the public network.

Compose binds the controller to host loopback and uses HTTP on its private
network. Its two sample agents share one physical host; their labels are example
metadata, not independent real-world monitoring locations. Configure HTTPS and
secure cookies before exposing the web service remotely.

Bodies, headers, request duration, database waits, worker concurrency and batch
sizes are bounded. SQL values are parameterized, including filters; sort columns
and generic configuration table names use allowlists. Frontend content is rendered
as text and has a Content Security Policy. Redirects are disabled on credentialed
agent, analysis and notification requests.

## Secrets and outbound destinations

Store secrets in the environment or private service environment files. `.env`,
agent identity files and local work notes are ignored by Git. Public settings
responses omit database URLs, passwords, TLS key paths and LLM keys.

Notification credentials reference only `NRA_NOTIFY_*` variables. Slack requires
the entire secret webhook URL to be supplied through `url_env`; its value is never
returned to the browser. Generic webhook bearer tokens, Telegram tokens and SMTP
passwords use `secret_env`. SMTP requires verified STARTTLS. SMTP destinations and
HTTP provider URLs are administrator-managed outbound connections and may reach
internal services; restrict controller egress according to your trust policy.

## Advisory model boundary

LLM analysis receives an allowlisted evidence object. Passwords, tokens, operator
notes, diagnostic strings and arbitrary inventory objects are excluded. Optional
redaction pseudonymizes agent, endpoint and region identifiers. Model requests
explicitly treat evidence as untrusted data and expose no tools.

Both compatible API and Ollama output is validated locally against the expected
structure; cited observation IDs must exist in the supplied evidence. Invalid or
unavailable responses are recorded as failures. Output is advisory text and cannot
execute commands, scan networks, change configuration, alter endpoint state or
perform remediation. Qualitative model confidence is not a calibrated probability.

Requests have bounded input/output budgets, queue size, concurrency, retries,
cooldowns and daily reservations. Failed or interrupted requests retain their
worst-case reservation because provider billing may be uncertain. Estimated cost
limits require operator-supplied token prices and are not provider billing totals.
