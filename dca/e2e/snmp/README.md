# Native SNMP Profile E2E harness

Run on Linux/WSL or macOS. The harness is opt-in and excluded from normal builds.

It runs the production DCA server, full production DCA web build, the real
DataKit core/SNMP collector and the production WebSocket action handlers. Only
the upstream Console/Dataway service and a UDP SNMP device are local fixtures.
It does not bypass the production DCA authentication/permission middleware.

Build the web app first, then from the repository root:

```sh
mkdir -p dca/.tmp
go build -tags integration -o dca/.tmp/snmp-e2e-harness ./dca/e2e/snmp
E2E_ROOT="$PWD/dca/.tmp/snmp-e2e-run-$(date +%s)"
dca/.tmp/snmp-e2e-harness -component control \
  -root "$E2E_ROOT" \
  -web "$PWD/dca/web/build"
```

In a second terminal, start the real DataKit in the same run directory:

```sh
dca/.tmp/snmp-e2e-harness -component agent -root /absolute/path/from/first/terminal
```

DCA and DataKit run in separate processes, as in a normal deployment.

To additionally exercise the real host `dk_upgrader` control path, use a fresh
run directory for the control process, start the agent with `-host-channel`, and
start the upgrader in a third terminal:

```sh
dca/.tmp/snmp-e2e-harness -component agent -host-channel -root "$E2E_ROOT"
dca/.tmp/snmp-e2e-harness -component upgrader -root "$E2E_ROOT"
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase host
```

The upgrader runs its production debug entry point and production synchronization,
WebSocket handlers and HTTP reload forwarding. No OS service is installed and no
upgrade/restart-service operation is invoked. Workspace resolution uses the local
Dataway fixture. The `host` assertion phase creates, reloads, updates and deletes
the device profile through this channel, checking both metric values and cleanup.

The run directory must not exist. All generated configuration, SQLite data,
collected points and device request evidence stay inside that directory.
Stop both processes with Ctrl-C when done. Ports 4320, 4321, 4322, 19529 and UDP
11611 must be free.

- Manager login: `http://127.0.0.1:4320/sso/login?code=manager`
- Viewer login: `http://127.0.0.1:4320/sso/login?code=viewer`
- Test workspace: `wksp_snmp_e2e`
- Managed host: `snmp-e2e-host`
- `snmp-requests.jsonl`: actual UDP requests from the real collector.
- `uploads.log`: actual line protocol submitted by DataKit to the local sink.
- `agent/conf.d/snmp/extra_profiles/`: files saved through DCA.
- `agent/datakit.log`: real collector initialization/reload logs.

The manager has a custom role plus `dca.*` permission. The viewer has the same
custom role without that permission. Fixture credentials are test-only strings.

## Browser session expiry

The production server keeps its existing one-hour browser cookie lifetime.
Missing cookies return `401/session.expired`; valid read-only credentials still
return `403/permission.denied` for writes. The UI offers sign-in in a new window
and verifies the restored session before dismissing the prompt, keeping the
original editor and unsaved content mounted.

For a deterministic expiry test, send `POST` to
`http://127.0.0.1:4321/__e2e__/expire-session`. This invalidates only the fixture's
manager session until the next manager SSO exchange. Click Validate on an unsaved
draft, check the prompt, then use its actual sign-in link and return to continue.
The fixture's Console integration redirects through the normal DCA SSO handler.
These fixture endpoints listen only on loopback and are excluded from production
builds; production authentication is never bypassed.

To update just the DCA/fixture process while preserving a preview directory, stop
its control process and start the rebuilt harness with `-resume-control` and the
same `-root`/`-web`. This requires an existing `dca.sqlite`. The agent/upgrader
can continue running and reconnect to the restarted DCA.

## Blacklist pull fixture

`/v1/datakit/pull` returns a Dataway pull document directly, with `filters: {}`
and a numeric `pull_interval` in nanoseconds. The fixture has no blacklist rules
by default. DataKit fetches this document itself and persists it in `data/.pull`;
DCA reads that cache through the normal WebSocket action. Console API envelopes
and authentication error codes must not be returned from this endpoint.
Successful Console responses omit `errorCode`; unknown fixture routes return 404.

Run the fixture contract tests with:

```sh
go test -tags integration ./dca/e2e/snmp -run TestFixture -count=1
```

## Device and expected values

| OID | Value |
| --- | --- |
| `1.3.6.1.2.1.1.2.0` | Device sysObjectID `1.3.6.1.4.1.987654321.1` |
| `1.3.6.1.4.1.987654321.1.0` | Integer `42` |
| `1.3.6.1.4.1.987654321.2.0` | Integer `84` |

Use a native profile matching `1.3.6.1.4.1.987654321.*`, inheriting `_base.yaml`,
with a scalar metric named `e2e_profile_metric`. Before creating and reloading
this profile, its custom metric must not appear in the uploads. After reload,
it must appear with value 42. Change the metric OID to the second custom OID,
save without reloading, and confirm the old value remains active. Reload and
confirm value 84. This proves the file was loaded by the collector, not just
written successfully.

## Browser scenarios

1. Log in through production SSO, select the host, open collector configuration
   and SNMP Profiles. Check built-in profiles are read only.
2. Create a draft, replace its example YAML, validate and save. Verify the real
   file and SHA-256 revision, then reopen it in the browser.
3. Reload DataKit through the UI; verify UDP OIDs and submitted metric values.
4. Edit and save; verify changes do not affect running collection until reload.
5. Invalid YAML/missing inheritance retains edits and leaves the saved file intact.
6. Import a `.yaml` file, save it and verify disk content.
7. Simulate an external edit and verify a stale editor cannot overwrite it.
8. Check unsaved navigation protection and copying an internal profile to custom.
9. Log in as viewer; verify controls are read only and backend mutations return 403.
10. Delete a test custom file and reload; verify removal from disk and collection.

These tests cover a local SNMPv2c simulator, not a customer's hardware or cloud
ingestion service. SNMPv3, Docker deployment and real-device OID behavior require
separate environment-specific validation.

## Runtime/API assertions

Use Python 3 after performing the corresponding browser step:

```sh
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase metric42
# Edit the browser profile to OID ...987654321.2.0 and save without reload:
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase saved84
# Reload through the UI:
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase metric84
# Exercise negative cases and concurrency over real HTTP/WebSocket:
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase api
# Delete e2e-browser.yaml and reload through the UI:
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase deleted
# Remove the import/copy fixtures through DCA and reload:
python3 dca/e2e/snmp/verify.py --root "$E2E_ROOT" --phase cleanup
```

Each successful assertion is appended to the run directory's `assertions.jsonl`.
`profile.yaml` and `_e2e-import.yaml` provide the browser test inputs. Save the
main browser-created device profile as `e2e-browser.yaml` to use these commands.

## Several active local preview instances

With the control/fixture already running, start one supervisor per isolated root
and HTTP port. `preview` creates the root and preserves existing configuration,
Pipeline and Profile files across restarts. For example, from the repository root
in WSL, using the harness binary built with `-tags integration`:

```sh
./dca/.tmp/dca-active-preview -component preview \
  -root /absolute/path/to/preview/03 \
  -host-name sbc-active-03 -api-listen 127.0.0.1:19533 \
  -display-ip 127.0.0.13 \
  -tags project=SBC,env=stage,region=cn-north,team=qa,service=collector-lab \
  -collectors cpu,mem,disk,diskio,net,swap,system -duration 8h
```

The preview adds local SNMP, logging and Prometheus configurations, plus Pipeline
examples. Each instance runs real DataKit collectors and connects to production
DCA handlers for configuration, Pipeline, Profile, stats and logs. Logical host
names and loopback display IPs distinguish processes on the same local machine;
they do not represent separate physical hosts.

The test-only restart handler signals its own child process, and the supervisor
launches it again. It never restarts an OS DataKit service. Check both the new
`start_time` after reconnection and preserved configuration files. The supervisor
exits after its configured lifetime or SIGTERM; this preview does not verify a
production upgrade installation.
