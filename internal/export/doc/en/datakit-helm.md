# Helm Installation

This document describes how to install, configure, and upgrade DataKit in Kubernetes with Helm. Custom settings go in *values.yaml*, which the Chart uses to generate Kubernetes deployment resources.

## Installation and Configuration {#install-config}

### Prerequisites {#helm-prerequisites}

- Helm 3 or later and kubectl installed, with access to the target Kubernetes cluster.
- Permissions to create the DataKit workload and its required resources.
- A complete DataWay URL, including the token, or a Kubernetes Secret containing that URL.

The examples use `datakit` as both the Helm release name and namespace. Run commands from the directory containing *values.yaml*.

### Choose Versions {#version-install}

The Helm Chart version controls the installation templates; the DataKit image version controls the running program:

- `--version` selects the Chart version. The commands below use `2.14.1` as an example; replace it with the published version you need.
- `image.tag` selects the DataKit image version. If unset, it defaults to the Chart's `appVersion`. To keep the same image when upgrading only the Chart, set `image.tag` in *values.yaml* to your current image version.

```shell
CHART_VERSION=2.14.1
```

### View Default Values {#download-config}

View the complete defaults for the selected version:

```shell
helm show values datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION"
```

### Prepare values.yaml {#values-configuration}

Create *values.yaml* in the current directory and add one of the DataWay configurations from the next section. Add other settings as needed. Omitted settings use Chart defaults, so you do not need to copy the entire default configuration.

When combining examples, merge settings under their existing keys. For example, keep one top-level `datakit` entry containing both `dataway_url` and `global_tags`.

### Configure DataWay {#helm-dataway}

All three options configure the container's `ENV_DATAWAY` environment variable and work with both DaemonSet and Deployment. Choose one:

| Configuration                | `dataway_secret_enabled` | `dataway_secret_create` | Credential source                       |
| ---------------------------- | ------------------------ | ----------------------- | --------------------------------------- |
| Literal URL (default)        | `false`                  | Ignored                 | Helm values                             |
| Secret created by the Chart  | `true`                   | `true` (default)        | Helm values                             |
| Reference an existing Secret | `true`                   | `false`                 | Secret managed by you or another system |

#### Literal URL {#literal-dataway}

Replace the example URL and token with your actual values:

```yaml
datakit:
  dataway_url: "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>"
```

#### Chart-Managed Secret {#create-dataway-secret}

The Chart creates a Secret from `dataway_url` and configures the container to obtain `ENV_DATAWAY` from that Secret:

```yaml
datakit:
  dataway_url: "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>"
  dataway_secret_enabled: true
  dataway_secret_create: true
  dataway_secret_name: datakit-dataway-secret
  dataway_secret_key: ENV_DATAWAY
```

`dataway_secret_create` defaults to `true`, so existing Secret configurations continue to work. This mode still requires the complete URL in Helm values. Base64 encoding in a Secret is not encryption. If credentials must stay out of Helm values, use the next option.

#### Existing Secret {#external-dataway-secret}

Helm Chart **2.14.1 and later** supports referencing a Secret managed by you or another system. Helm values need only the Secret name and key, without credentials. This is a Chart capability and does not require a DataKit image upgrade.

For example, prepare a Secret named `datakit-dataway` in the same namespace as the DataKit Pod. Its `url` key must contain the complete DataWay URL, including the token. Configure *values.yaml* as follows:

```yaml
datakit:
  dataway_url: ""
  dataway_secret_enabled: true
  dataway_secret_create: false
  dataway_secret_name: datakit-dataway
  dataway_secret_key: url
```

- `dataway_secret_name`: the Secret to reference, in the same namespace as the DataKit Pod.
- `dataway_secret_key`: the key containing the complete URL. It can be `url` or another name; it does not have to be `ENV_DATAWAY`.
- The container environment variable is always named `ENV_DATAWAY`. Do not also define it in `extraEnvs`.

The Chart only creates the reference. It does not create or read the Secret, and it ignores `dataway_url`. The name and key must be nonempty. Rendering does not require the Secret to exist. If the Secret or key is missing at startup, Kubernetes waits and retries, without falling back to a literal URL.

**Updating credentials**: Secret updates do not change environment variables in running containers. After confirming that the Secret has been updated, restart the workload using the appropriate command below. Adjust the resource name and namespace for your deployment:

```shell
# DaemonSet
kubectl rollout restart daemonset/datakit -n datakit

# Deployment
kubectl rollout restart deployment/datakit -n datakit
```

**Migrating from a Chart-managed Secret**: Prepare the external Secret under a new name and confirm it is ready before changing values and upgrading. Helm may delete the previously Chart-managed Secret during the upgrade; using a new name keeps the new reference unaffected. The external Secret's lifecycle remains the responsibility of its manager.

### Install DataKit {#datakit-install}

```shell
helm install datakit datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION" \
  -n datakit --create-namespace \
  -f values.yaml
```

### Check Workload Status {#helm-status}

```shell
helm list -n datakit
kubectl get daemonset,deployment,pod -n datakit -l app.kubernetes.io/instance=datakit
```

The default workload is a DaemonSet. Once the workload is ready, check the collected data in <<<custom_key.brand_name>>>.

## Common Configuration {#common-configuration}

Merge these optional settings into *values.yaml* before installation, or apply them to an existing deployment with [Helm upgrade](datakit-helm.md#datakit-upgrade).

### Select Deployment Nodes {#helm-scheduling}

Use `nodeSelector` or `affinity` in *values.yaml* to select deployment nodes for DataKit. Both apply to DaemonSet and Deployment workloads, accept native Kubernetes structures, and default to `{}`, adding no scheduling constraints. The default DaemonSet still covers all eligible nodes.

For nodes already labeled `example.com/project=project-a`, the following configuration deploys DataKit only on those nodes:

```yaml
nodeSelector:
  example.com/project: "project-a"
```

Use strings for `nodeSelector` label values. To select multiple project label values, use required node affinity instead. This example allows `project-a` and `project-a-shared`:

```yaml
affinity:
  nodeAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
        - matchExpressions:
            - key: example.com/project
              operator: In
              values:
                - project-a
                - project-a-shared
```

- When both `nodeSelector` and required node affinity are set, both must match. If no nodes match, DataKit does not fall back to other nodes. Preferred affinity cannot guarantee this restriction.
- Node selection only controls where DataKit runs; it does not automatically restrict cluster-wide collection or access permissions. Nodes without DataKit lack local log and metric collection.
- For independent project deployments, use different Helm release names and namespaces with non-overlapping node selections. If setting `fullnameOverride`, use a different value for each project to avoid name conflicts for cluster-scoped resources.

Use `-f values.yaml` with these settings for every installation and [upgrade](datakit-helm.md#datakit-upgrade).

### Enable Collectors {#helm-default-config}

`datakit.default_enabled_inputs` is a comma-separated collector list. Setting it replaces the entire list. When adding a collector, retain the collectors you need from the selected Chart version's defaults.

The following example appends `rum` to the default list:

```yaml
datakit:
  default_enabled_inputs: statsd,dk,cpu,disk,diskio,mem,swap,system,hostobject,net,host_processes,container,kubernetesprometheus,rum
```

### Configure Collector Election {#helm-election}

Collector election prevents multiple DataKit instances from collecting the same shared data. The Chart defaults are:

```yaml
datakit:
  enabled_election: true
  election_operator_url: ""
```

With an empty `election_operator_url`, DataWay/Kodo coordinates the election. To use DataKit Operator, set this field to its HTTPS URL. For version and permission requirements and provider selection rules, see [DataKit Operator election](election.md#operator-election).

### Set Global Tags {#helm-tag}

This example retains the default host tags and adds `env=prod`. Separate tags with commas:

```yaml
datakit:
  global_tags: host=__datakit_hostname,host_ip=__datakit_ip,env=prod
```

### Set Environment Variables {#helm-env}

Add environment variables through `extraEnvs`. For example, set the DataKit self-monitoring collection interval to 30 seconds:

```yaml
extraEnvs:
  - name: ENV_INPUT_DK_INTERVAL
    value: "30s"
```

If `extraEnvs` already exists, append entries to that list. Use the dedicated DataWay settings described above. For other variables, see [Container Environment Variables](datakit-daemonset-deploy.md#using-k8-env) and the relevant collector documentation.

### Mount Extra Files {#helm-extra-volumes}

`extraVolumes` defines additional Pod volumes, and `extraVolumeMounts` mounts them in the DataKit container. Both default to empty lists and preserve existing mounts. Volume names and mount paths must not duplicate existing entries. GKE Autopilot Partner mode does not support these options.

For example, store your internal CA certificate in PEM format in a `datakit-internal-ca` Secret in the same namespace, under the key `internal-ca.crt`, then configure:

```yaml
extraVolumes:
  - name: datakit-internal-ca
    secret:
      secretName: datakit-internal-ca
extraVolumeMounts:
  - name: datakit-internal-ca
    mountPath: /etc/ssl/certs/internal-ca.crt
    subPath: internal-ca.crt
    readOnly: true
```

The user manages the Secret; the Chart only references it. Use an HTTPS DataWay URL and keep certificate verification enabled: set `tls_insecure=false` and leave `ENV_DATAWAY_TLS_INSECURE` unset (even the string `false` skips verification). The DataWay server certificate must match the URL hostname, be within its validity period, and include the complete certificate chain. After updating a Secret mounted with `subPath`, recreate Pods through a rolling restart.

### Mount Collector Configuration {#helm-config}

Use `dkconfig` to mount collector configuration files. `path` is the file path inside the container, under */usr/local/datakit/conf.d/*; `name` is the file name; `value` contains its configuration.

The standard Chart mounts the host root directory at */rootfs* inside the container. This example collects the host's */var/log/syslog* through */rootfs/var/log/syslog* in the container. Adjust the path to match your log file:

```yaml
dkconfig:
  - path: "/usr/local/datakit/conf.d/logging.conf"
    name: logging.conf
    value: |-
      [[inputs.logging]]
        logfiles = ["/rootfs/var/log/syslog"]
        source = "syslog"
```

For complete settings, see the [Logging Collector](../integrations/logging.md), or the corresponding sample file under */usr/local/datakit/conf.d/* in the container.

### Mount Pipeline {#helm-pipeline}

Pipeline files also use `dkconfig`, with paths under */usr/local/datakit/pipeline/*. This example adds an `env` field to logs:

```yaml
dkconfig:
  - path: "/usr/local/datakit/pipeline/test.p"
    name: test.p
    value: |-
      add_key(env, "prod")
```

To mount both a collector configuration and a Pipeline, put both entries in the same `dkconfig` list. To use this script in the logging collector above, add `pipeline = "test.p"` to its `[[inputs.logging]]` configuration. For more details, see the [Pipeline documentation](../pipeline/index.md).

## Upgrade {#datakit-upgrade}

Keep your existing *values.yaml*, review the target Chart's defaults, and adjust settings as needed. If the original file is unavailable, export the current release's custom values:

```shell
helm get values datakit -n datakit -o yaml > values.yaml
```

Select the target Chart version and upgrade:

```shell
CHART_VERSION=2.14.1
helm upgrade datakit datakit \
  --repo https://pubrepo.<<<custom_key.brand_main_domain>>>/chartrepo/datakit \
  --version "$CHART_VERSION" \
  -n datakit \
  -f values.yaml
```

To keep the current DataKit image version, explicitly set `image.tag` in *values.yaml*. After upgrading, [check workload status](datakit-helm.md#helm-status).

## Uninstall {#datakit-uninstall}

```shell
helm uninstall datakit -n datakit
```

Uninstalling deletes resources managed by this release, including a DataWay Secret created by the Chart. A Secret that is independently managed outside the release and only referenced by the Chart is retained.

## Special Environments {#special-environments}

### GKE Autopilot {#gke-autopilot}

For Google Kubernetes Engine Autopilot clusters, follow the [GCP GKE Autopilot deployment guide](gcp-gke-autopilot.md) to choose the collection mode, Chart, and required permissions.

## Common Parameters {#config-reference}

The table lists common parameters for the standard DataKit Chart. For the complete configuration and defaults of your selected version, use `helm show values` as described in [View Default Values](datakit-helm.md#download-config).

| Parameter                        | Default                         | Description                                                    |
| -------------------------------- | ------------------------------- | -------------------------------------------------------------- |
| `datakit.dataway_url`            | Set the actual URL              | Complete DataWay URL; unused with an existing Secret           |
| `datakit.dataway_secret_enabled` | `false`                         | Read `ENV_DATAWAY` from a Secret                               |
| `datakit.dataway_secret_create`  | `true`                          | Create the Secret in Secret mode; available since Chart 2.14.1 |
| `datakit.dataway_secret_name`    | `datakit-dataway-secret`        | Secret name                                                    |
| `datakit.dataway_secret_key`     | `ENV_DATAWAY`                   | Key holding the complete DataWay URL                           |
| `datakit.default_enabled_inputs` | See selected version's defaults | Collector list; setting it replaces the entire list            |
| `datakit.global_tags`            | See selected version's defaults | Comma-separated global tags                                    |
| `datakit.log_level`              | `info`                          | DataKit log level                                              |
| `datakit.http_listen`            | `0.0.0.0:9529`                  | DataKit HTTP listen address                                    |
| `workload.kind`                  | `DaemonSet`                     | Workload type; also supports `Deployment`                      |
| `workload.replicas`              | `1`                             | Number of Deployment replicas                                  |
| `nodeSelector`                   | `{}`                            | Node label selector; use strings for label values               |
| `affinity`                       | `{}`                            | Native Kubernetes affinity; use required node affinity to restrict nodes |
| `image.tag`                      | Empty; uses Chart `appVersion`  | DataKit image version                                          |
| `extraEnvs`                      | No extra environment variables  | Additional environment variable list                           |
| `extraVolumes`                   | `[]`                            | Additional Pod volumes                                         |
| `extraVolumeMounts`              | `[]`                            | Additional DataKit container mounts                            |
| `dkconfig`                       | `[]`                            | Collector configuration and Pipeline files                     |
| `resources`                      | See selected version's defaults | Container CPU and memory requests and limits                   |
| `iploc.enable`                   | `false`                         | Install the IP location database                               |
| `kubeStateMetricsEnabled`        | `false`                         | Deploy the bundled `kube-state-metrics`                        |
| `MetricsServerEnabled`           | `false`                         | Deploy the bundled `metrics-server`                            |

## Troubleshooting {#faq}

### DataWay Secret Configuration {#secure-dataway}

For Helm Secret settings, see [Configure DataWay](datakit-helm.md#helm-dataway). If a container cannot start after enabling Secret mode, check that the Secret is in the Pod's namespace and that its name and key match the values.

For installation with native Kubernetes YAML, see [Configure DataWay with a Secret](datakit-daemonset-deploy.md#env-dataway-secret).

### Legacy PodSecurityPolicy {#pod-security-policy}

Kubernetes 1.25 removed `PodSecurityPolicy`. After a cluster upgrade, an old Helm release that still records this resource, such as a previously enabled `kube-state-metrics` dependency, may fail to upgrade with:

```text
no matches for kind "PodSecurityPolicy" in version "policy/v1beta1"
```

#### Back Up Configuration {#get-values}

```shell
helm get values datakit -n datakit -o yaml > values.yaml
helm get manifest datakit -n datakit > release-manifest.yaml
```

These files help inspect and recover configuration; they are not a complete Helm release backup. They may contain credentials and must be stored securely.

#### Migrate Release Records {#delete-values}

Choose a Chart compatible with the current Kubernetes version, then follow the [Helm deprecated API migration guide](https://helm.sh/docs/topics/kubernetes_apis/#updating-api-versions-of-a-release-manifest){:target="_blank"} to back up and migrate the release records stored in the cluster. Do not clear history by deleting `sh.helm.release.v1.*` Secrets: Helm would lose the original release's management records.

#### Upgrade After Migration {#reinstall}

After migration, deploy the compatible version with the [upgrade command](datakit-helm.md#datakit-upgrade) above. Before future Kubernetes upgrades, check and update Charts and deployed releases that still use deprecated APIs.
