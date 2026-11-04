# OpenAPI local deployment simulation

The opt-in harness runs one production DCA server, three actual DataKit core
processes with the CPU collector, and three production upgrader debug processes.
Each node has an isolated directory, HTTP port, PID and configuration files.
The integration binary also registers the memory, disk and SNMP collectors and
releases the production built-in SNMP profiles into each isolated node.

OpenAPI uses a synthetic deployment token verified locally by production DCA
middleware. Browser SSO, workspace permissions and Dataway endpoints use local
HTTP fixtures on loopback. No platform API Key, generated TLS certificate or
external workspace is used by this local simulation.

The upgrader uses its production configuration forwarding, WebSocket handlers and
restart logic. Its OS service manager is replaced, only inside this integration
binary, with a supervisor that starts and stops the Python runner's own child
processes. No installed service is created, stopped or restarted. The simulation
therefore checks real DK PID changes and post-restart collection, while leaving
systemd, launchd, Windows SCM and installation behavior outside its coverage.

## Run on Linux/WSL

From the repository root, with generated build metadata available:

```sh
mkdir -p dca/.tmp/openapi-bin
go build -tags integration -o dca/.tmp/openapi-bin/harness ./dca/e2e/openapi
sudo python3 dca/e2e/openapi/simulate.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness"
```

Root is required because the production upgrader checks administrator privileges
before restarting a service. All service control is still restricted to isolated
child processes. The integration binary is excluded from normal builds.

Python 3 is required. All listeners use loopback and dynamically
allocated ports. The runner writes logs, actual uploaded points, configuration
backups, the SQLite database and `report.json` to a unique directory under `/tmp`.
It stops its children in a `finally` block and preserves evidence for inspection.

For a browser preview, build the Guance frontend using the repository's normal
brand configuration, then run:

```sh
sudo python3 dca/e2e/openapi/simulate.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness" --serve --web "$PWD/dca/web/build"
```

The runner prints the local SSO login URL and writes `environment.json`. It seeds
one CPU configuration on each of three nodes and keeps them available for up to
two hours (`--duration` can shorten this). Ctrl+C/SIGTERM stops the owned children.
Browser SSO, workspace permissions and release metadata use local fixtures;
OpenAPI deployment tokens are verified locally by production middleware. No upgrade download is provided.
This server serves the current production frontend, including the session-based
batch configuration dialog, persisted task history, and real OpenAPI endpoints.
Select hosts, then choose **Batch operations → Edit collector configuration**.
After stopping a preview, `--root /tmp/dca-openapi-e2e-... --port 57297` reuses
its configurations, database and task history for testing a new build. Do not
reuse a directory while its previous runner is still active.

## Scenarios

- Three actual DK/upgrader pairs register through the production protocol.
- Missing/invalid deployment tokens, other deployments' credentials and mixed-workspace
  targets are rejected by production DCA middleware.
- A batch creates the same configuration on three nodes and reloads each DK.
  Actual CPU points must contain the configured generation tag from every node.
- Reusing an idempotency key returns the original task; changed content conflicts.
- A local edit makes one target's revision stale. That target fails without
  overwriting the edit, while the other two finish. Reading a fresh revision and
  submitting a new task repairs the failed node.
- Batch deletion removes files and stops the live CPU collectors after reload.
- Saving without reload leaves the collector inactive.
- Batch restart calls production upgrader logic, changes all three DK PIDs and
  resumes real collection from the saved configuration.
- Stopping one DK makes only its configuration operation fail; remaining targets
  still complete.

This is a three-node functional simulation, not a load test or a live Guance
deployment test. `manage.py` remains the client for testing a real DCA endpoint
using `DCA_OPENAPI_TOKEN` from its environment. Use `--list-workspaces` to discover
connected workspaces; a single workspace is selected automatically. With multiple
workspaces, use `--workspace` or `DCA_WORKSPACE_UUID`.


Before submitting a mutation, `manage.py` saves the complete request (including
original revisions and content) to a private `0600` file and prints its path and
idempotency key. The deployment token is never stored. If the response is lost,
replay that file instead of reading new revisions:

```sh
python3 dca/e2e/openapi/manage.py --url https://your-dca.example.com \
  --request-file /path/from/first-submission.json --wait
```

Use `--request-file /private/path/new-request.json` on the first call to choose
its location. An explicit `--idempotency-key` requires a request file. Existing
files replay only the original origin, workspace, key and payload; conflicting
arguments are rejected. These files may contain collector credentials: keep them
private and remove them after confirming the final task result. To run the
lost-response regression without a DCA server:

```sh
python3 -m unittest discover -s dca/e2e/openapi -p 'test_manage.py'
```

## Verify additional collectors and SNMP profiles

Run the reproducible collector checks with the same integration binary:

```sh
sudo python3 dca/e2e/openapi/verify_collectors.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness"
```

This uses a separate temporary environment with three real DK/upgrader pairs.
CPU, memory and disk each exercise batch create, update and delete, read-back
and SHA-256 revisions, duplicate creation rejection, backup contents, save-only
behavior, reload and tagged metric uploads from every host. CPU updates also
verify real process restarts; memory updates exercise one-host revision conflicts
and repair using a fresh revision. Deletion verifies file absence, a 404 response
and stopped collector instances.

The browser-session SNMP profile API is tested on all three nodes for validation
without writes, create/read/update/delete, stale update/delete rejection,
built-in read-only protection, invalid YAML, missing inheritance, path traversal
and reload responses. SNMP YAML profiles use the dedicated single-host API;
the profile batch API has its own `resource: "snmp_profile"` mode. No physical
SNMP device polling is simulated by this suite.

The runner preserves `collector-report.json`, task target results, uploaded
measurements, backups and logs, then stops all owned child processes.

For the persisted SNMP Profile batch path, run:

```sh
sudo python3 dca/e2e/openapi/verify_batch_profiles.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness"
```

This starts three real SNMP collectors without discovery targets and checks
batch create/update/delete, file contents and revisions, backup contents and
permissions, profile-cache reload, duplicate creation, stale revisions, missing
files and per-host inheritance/deletion dependencies. Failure on one host must
not cancel other targets or later batches. Evidence is in
`batch-profile-report.json`; all owned child processes stop afterward.

To verify the built-in template catalog and read-only YAML source used by the
batch dialog, run:

```sh
sudo python3 dca/e2e/openapi/verify_profile_templates.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness"
```

This checks the catalog and Cisco, Huawei and generic-router template contents
on three real DKs, copies a built-in template into custom overrides in one
batch, verifies the written files, then deletes the overrides. Original built-in
files must retain their SHA-256 revisions throughout. Evidence is preserved in
`profile-template-report.json`.

## Real console SSO with isolated test DKs

`serve_real.py` connects DCA browser login and permissions to the supplied real
console origins. OpenAPI still uses its own local deployment token, generated
for this test and stored in a private `0600` temporary file. DK Dataway responses
and OS service control remain isolated fixtures; no metrics are uploaded to
Guance. The printed environment file identifies both parts explicitly.

```sh
sudo python3 dca/e2e/openapi/serve_real.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness" --web "$PWD/dca/web/build" \
  --console-api https://your-console-api.example.com \
  --console-web https://your-console.example.com \
  --workspace wksp_your_test_workspace --port 57298
```

Configure the test workspace's DCA URL to `http://localhost:57298` and enter via
its normal SSO button. This loopback HTTP endpoint is for the local test only;
a deployed DCA must use HTTPS. No Guance API Key is created or required.

## Private browser URLs and legacy collector metadata

Build the frontend for the brand being tested, then run an isolated preview:

```sh
sudo python3 dca/e2e/openapi/private_preview.py \
  --binary "$PWD/dca/.tmp/openapi-bin/harness" --web "$PWD/dca/web/build" \
  --port 57301
```

Open `http://127.0.0.1:57301/console/dca`. The console web origin is deliberately
an internal Service hostname. `DCA_LOGIN_URL` points to a local SSO fixture and
`DCA_DOC_URL` to a local documentation fixture with a path prefix. Neither
fixture is a real platform or a deployed documentation site.

The default preview runs three native DKs with CPU collectors. Add
`--include-legacy` only for inventory compatibility tests to include one
explicitly labelled **legacy metadata simulator**. The simulator omits `enabled_collectors`
and replies to the production WebSocket stats action with one SNMP instance.
The collector facet must show CPU=3 and SNMP=1; selecting SNMP must match only
the simulator. This exercises legacy inventory backfill, not SNMP collection.
Repeat with a TrueWatch frontend build to check branding and help links.
All owned processes stop on SIGTERM/SIGINT or after one hour.

For a real test workspace, place its existing Dataway URL (including the write
Token) in a private file and add `--dataway-url-file /path/to/private-file`.
This mode enables the native hostobject and CPU collectors, keeps the normal
Dataway encoding, and checks that all three DKs resolve the requested workspace
through the real gateway. Startup fails and stops owned child processes if the
workspace cannot be verified. Test data is uploaded to that workspace. The
private file and generated configurations must not be committed or shared.
