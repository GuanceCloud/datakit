# DataKit Control App (DCA)

DCA is a tool for DataKit management which runs on a web server.

## Build DCA web server

The web server is based on Go framework [Gin](https://gin-gonic.com/).

### Development

- #### start

```shell
$ npm start
```

### Build web image

Build image

```shell
$ sh build-dca-image.sh 0.0.1 # build image
```

Run a container

```shell
$ docker run -d -p 8000:80 --rm dca:0.0.1 # run container
```

Or run a container with custom environment variables

```shell
$ docker run -d -p 8000:80 --rm -e DCA_CONSOLE_WEB_URL="https://console.<<<custom_key.brand_main_domain>>" -e DCA_CONSOLE_API_URL="https://console-api.<<<custom_key.brand_main_domain>>" -e DCA_LOG_LEVEL="info" dca:0.0.1
```
- `DCA_CONSOLE_API_URL`: console API host, default `https://console-api.<<<custom_key.brand_main_domain>>>`
- `DCA_CONSOLE_WEB_URL`: console web host, default `https://console.<<<custom_key.brand_main_domain>>>`
- `DCA_LOG_LEVEL`: log level, debug | info | warn | error (lowercase)
- `DCA_LOG_ENABLE_STDOUT`: whether to log to stdout

## DataKit AIX

The default host list excludes AIX hosts. A **DataKit AIX** entry is shown only
when the current workspace has AIX records updated within the last 24 hours,
including offline records outside the current page or search results. AIX uses
the same expiration policy as other DataKits: records older than 24 hours are
excluded from the list and removed at startup and by the hourly cleanup. The
entry disappears when the workspace has no unexpired AIX records and returns
when an AIX host registers again.

DCA uses an in-memory SQLite database by default; records do not survive a DCA
restart. Set `DCA_DB_PATH` to a database file for persistence, and mount its
parent directory on persistent storage when running DCA in a container.

AIX HTTP APIs use `/api/datakitaix/{list,listByID,searchValue,facets,operation/:type,restart,upgrade,getConfig,saveConfig}`.
The route fixes the host type; `agentType` query parameters cannot switch types.
Ordinary `/api/datakit/*` APIs only address non-AIX hosts. Both groups retain
workspace authorization and share the database and WebSocket transport.
Deploy the updated DCA frontend and backend together; older AIX pages using
`/api/datakit/*` must be reloaded.

The AIX list supports main configuration editing, restart, and upgrade through
`datakitaix-upgrader`. Click **Manage** on an AIX row to open its **Collector Configuration** page. Configuration requests use the same DCA get/save actions
as DataKit and are forwarded to the agent for validation and persistence. Saving
backs up the previous file as `.bak` and requires an explicit restart to apply.
Only the startup configuration file is editable; `http_api.listen` must stay
unchanged so the upgrader remains able to connect. Both the agent and upgrader
must support this feature; older versions return an unsupported-action/API error.
Pipelines, blacklist, logs, and runtime details are not exposed. Initial installation still requires an operator to
run the DataKit AIX installer on the host. AIX batch operations apply to selected
hosts explicitly selected in the AIX list; the native list's select-all-matching shortcut is not shown. Like ordinary DataKit, restart is available only when
the agent is running and its upgrader is connected. A stopped agent must be
started by an operator on the host.

AIX versions are fetched separately from ordinary DataKit versions. Set
`DCA_DATAKITAIX_BASE_URL` to the release directory for testing or private deployments:

```text
DCA_DATAKITAIX_BASE_URL=https://releases.example.com/datakitaix
```

By default, DCA uses its brand-specific static host (also configurable with
`DCA_STATIC_BASE_URL`) plus `/datakitaix`, just like ordinary DataKit.
`DCA_DATAKITAIX_BASE_URL` overrides only the AIX release directory, including
when testing uses a different path such as `/datakitaix-tw`. The directory must provide
`version` (JSON with a `version` string), `install-<version>.sh`, and the matching
AIX tar.gz and SHA256 files. Configure the same release source in the AIX
upgrader's `install_base_url`; DCA cannot discover that setting from registration.
AIX upgrade requests do not specify a target version;
the AIX upgrader resolves the latest version from its own release source. The
confirmation dialog shows a reference version and confirms completion when the
host is running with a newer version than before the operation. The DCA
version source must still match it for the update indicator to be accurate.
The AIX host downloads the installer and package directly; DCA does not transfer
packages. A version lookup failure disables the upgrade button but leaves the
host list and restart available. An accepted operation is asynchronous: confirm
completion from subsequent host status and version updates or the upgrader log.
