# Kubernetes
---

This document describes how to install DataKit in K8s via DaemonSet.

For Helm-based installation, see [Helm Installation](datakit-helm.md).

To deploy DataKit on GKE Autopilot, start with the [GCP GKE Autopilot deployment guide](gcp-gke-autopilot.md), choose Partner DaemonSet or Cloud API Deployment, and follow its installation steps.

## Installation {#install}

> **Installing DataKit 1.x:** The manifest download links in this section point to the DataKit `2.x` `/datakit-v2/` path by default. To install DataKit `1.x`, replace `/datakit-v2/` with `/datakit/` in the URLs. The static resource domain in each URL is rendered for the current documentation brand.

<!-- markdownlint-disable MD046 -->
=== "DaemonSet"

    Download [`datakit.yaml`](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit.yaml){:target="_blank"}, in which many [default collectors](datakit-input-conf.md#default-enabled-inputs) are turned on without configuration.
    
    ???+ note
    
        If you want to modify the default configuration of these collectors, you can configure them by [mounting a separate conf in `ConfigMap` mode](k8s-config-how-to.md#via-configmap-conf). Some collectors can be adjusted directly by means of environment variables. See the documents of specific collectors for details. All in all, configuring the collector through [`ConfigMap`](https://kubernetes.io/docs/tasks/configure-pod-container/configure-pod-configmap/){:target="_blank"} is always effective when deploying the DataKit in DaemonSet mode, whether it is a collector turned on by default or other collectors.
    
    Modify the Dataway configuration in `datakit.yaml`
    
    ```yaml
        - name: ENV_DATAWAY
            value: https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN> # Fill in the real address of DataWay here
    ```
    
    If you choose another node, change the corresponding DataWay address here, such as AWS node:
    
    ```yaml
        - name: ENV_DATAWAY
            value: https://aws-openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>
    ```
    
    Install yaml
    
    ```shell
    $ kubectl apply -f datakit.yaml
    ```
    
    After installation, a DaemonSet deployment of DataKit is created:
    
    ```shell
    $ kubectl get pod -n datakit
    ```

=== "Deployment"

    DataKit can also be deployed as a regular Deployment by downloading [*datakit-deployment.yaml*](https://static.<<<custom_key.brand_main_domain>>>/datakit-v2/datakit-deployment.yaml){:target="_blank"}. Compared to DaemonSet deployment, only minor adjustments are required while maintaining essentially the same configuration parameters.

<!-- markdownlint-enable MD046 -->

### Resource Limits {#requests-limits}

DataKit has set default Requests and Limits. If the DataKit container status changes to OOMKilled, you can customize and modify the configuration.

<!-- markdownlint-disable MD046 -->
=== "Yaml"

    The approximate format in *datakit.yaml* is as follows:

    ```yaml
    ...
                resources:
                  requests:
                    cpu: "200m"
                    memory: "128Mi"
                  limits:
                    cpu: "2000m"
                    memory: "4Gi"
    ...
    ```

=== "Helm"

    The approximate format in Helm values.yaml is as follows:

    ```yaml
    ...
        resources:
          requests:
            cpu: "200m"
            memory: "128Mi"
          limits:
            cpu: "2000m"
            memory: "4Gi"
    ...
    ```
<!-- markdownlint-enable MD046 -->

For specific configurations, refer to the [official document](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/#requests-and-limits){:target="_blank"}.

### Security Restrictions {#security-context}

DataKit is recommended to run as the root user and in privileged mode. However, it also supports running as a non-root user with permission controls, though this may affect the collection of some data. The following steps can be used to reduce the privilege level of the DataKit container while ensuring it can collect network data, container data, etc.

**Prerequisites:**

- Kubernetes cluster
- Node access permissions (to perform host-level configuration)
- The DataKit image includes a `datakit` user with UID 10001 (DataKit images version 1.83.0 and later have the `datakit` user created; the default user remains `root`)

**Configuration Steps:**

1. **Create user groups and set permissions on the host.** Execute the following commands on each Kubernetes node:

    ```bash
    # Create a dedicated user group
    groupadd datakit-reader

    # Set log directory permissions
    chgrp -R datakit-reader /var/log/pods
    chmod -R g+rx /var/log/pods

    # Set Docker socket permissions (if used)
    chgrp datakit-reader /var/run/docker.sock
    chmod g+r /var/run/docker.sock

    # Set Containerd socket permissions
    chgrp datakit-reader /var/run/containerd/containerd.sock
    chmod g+r /var/run/containerd/containerd.sock

    # Set CRI-O socket permissions (if used)
    chgrp datakit-reader /var/run/crio/crio.sock
    chmod g+r /var/run/crio/crio.sock

    # Set Kubelet directory permissions
    chgrp -R datakit-reader /var/lib/kubelet/pods
    chmod -R g+rx /var/lib/kubelet/pods
    ```

1. **Obtain the user group GID.** Execute the following command on each node to get the GID of the `datakit-reader` group:

    ```bash
    getent group datakit-reader | cut -d: -f3
    ```

    Note the output GID value (e.g., `12345`), which will be needed in the next step.

1. **Configure the Kubernetes Deployment/DaemonSet.** Update your DataKit Kubernetes configuration file:

    ```yaml
    apiVersion: apps/v1
    kind: DaemonSet  # Or Deployment
    metadata:
      name: datakit
      namespace: monitoring
    spec:
      template:
        spec:
          # Security context configuration
          securityContext:
            runAsUser: 10001  # UID of the datakit user
            runAsGroup: 10001 # GID of the datakit user
            fsGroup: 10001    # Filesystem group
            supplementalGroups: [12345]  # GID of the datakit-reader group obtained in the previous step
          containers:
          - name: datakit
            image: your-datakit-image:tag
            # Container security context
            securityContext:
              privileged: false             # Disable privileged mode
              allowPrivilegeEscalation: false
              readOnlyRootFilesystem: true  # Optional: Set root filesystem as read-only
              capabilities:
                drop: ["ALL"]  # Drop all capabilities
                add: ["SYS_ADMIN", "SYS_PTRACE", "DAC_READ_SEARCH", "NET_RAW"] # Add necessary capabilities
        # Other content...
    ```

**Notes:**

- When running as a non-root user, the following functionalities of DataKit may be restricted:
    - Collection of some system metrics: Certain system files and directories requiring root permissions may be inaccessible.
    - Limited container runtime data: If the container socket and container log directories are not at the default paths, remounting and re-authorization are required.
    - Missing kernel-level metrics: Some system calls requiring privileged capabilities cannot be executed.
- This configuration requires host-level permission settings on each Kubernetes node.
- When nodes are scaled up, the permission setting steps must be repeated on the new nodes.
- Consider using configuration management tools (Ansible, Chef, Puppet) to automate node configuration.

**Reverting to Root Mode:**

If the non-root mode cannot meet your monitoring requirements, you can revert to root mode at any time:

1. Remove the `runAsUser`, `runAsGroup`, and `supplementalGroups` configurations from the YAML.
1. Set `privileged` to `true`.
1. Redeploy DataKit.

For more Datakit security related information, see [here](datakit-security.md).

### Kubernetes Tolerance Configuration {#toleration}

DataKit is deployed on all nodes in the Kubernetes cluster by default (that is, all stains are ignored). If some node nodes in Kubernetes have added stain scheduling and do not want to deploy DataKit on them, you can modify `datakit.yaml` to adjust the stain tolerance:

```yaml
      tolerations:
      - operator: Exists    <--- Modify the stain tolerance here
```

For specific bypass strategies, see [official doc](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration){:target="_blank"}。

### Health Check {#liveness-probe}

[:octicons-tag-24: Version-2.5.0](changelog-2026.md#cl-2.5.0)

*datakit.yaml* includes a livenessProbe based on `/v1/health` by default, which checks whether DataKit internal components (e.g., container runtime) can self-recover:

```yaml
livenessProbe:
  httpGet:
    path: /v1/health
    port: http-port
    scheme: HTTP
  initialDelaySeconds: 120
  periodSeconds: 15
  timeoutSeconds: 3
  failureThreshold: 4
```

The `/v1/health` endpoint is only available in DataKit >= 2.5.0. If you deploy the new *datakit.yaml* with an older DataKit image, the missing endpoint will cause the livenessProbe to fail continuously, and the Pod will enter CrashLoop. Ensure the image version matches the YAML version, or remove this configuration block manually.

Helm users can control this feature via `componentHealthLivenessProbe.enabled`, which is disabled by default.

## Collector Configuration {#input-config}

There are two ways to configure collectors in DataKit for Kubernetes:

1. ConfigMap: Append collector configurations by injecting a ConfigMap.
1. Environment Variables: Inject a complete TOML collection configuration through a specific environment variable.

### ConfigMap Settings {#configmap-setting}

The opening of some collectors needs to be injected through ConfigMap. The following is an injection example of MySQL and Redis collectors:

```yaml
# datakit.yaml

volumeMounts: #  this configuration have existed in datakit.yaml, and you can locate it by searching directly
- mountPath: /usr/local/datakit/conf.d/db/mysql.conf
  name: datakit-conf
  subPath: mysql.conf
    readOnly: true
- mountPath: /usr/local/datakit/conf.d/db/redis.conf
  name: datakit-conf
  subPath: redis.conf
    readOnly: true

# append directly to the bottom of datakit.yaml
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: datakit-conf
  namespace: datakit
data:
    mysql.conf: |-
          [[inputs.mysql]]
               ...
    redis.conf: |-
          [[inputs.redis]]
               ...
```

### ENV Set Collectors {#env-setting}

The opening of some collectors can also be injected through `ENV_DATAKIT_INPUTS`. The following is an injection example of MySQL and Redis collectors:

- The approximate format in `datakit.yaml` is

```yaml
spec:
  containers:
    - env
    - name: ENV_XXX
      value: YYY
    - name: ENV_DATAKIT_INPUTS
      value: |
        [[inputs.mysql]]
          interval = "10s"
          ...
        [inputs.mysql.tags]
          some_tag = "some_value"

        [[inputs.redis]]
          interval = "10s"
          ...
        [inputs.redis.tags]
          some_tag = "some_value"
```

- The approximate format in Helm values.yaml is

```yaml
  extraEnvs: 
    - name: "ENV_XXX"
      value: "YYY"
    - name: "ENV_DATAKIT_INPUTS"
      value: |
        [[inputs.mysql]]
          interval = "10s"
          ...
        [inputs.mysql.tags]
          some_tag = "some_value"

        [[inputs.redis]]
          interval = "10s"
          ...
        [inputs.redis.tags]
          some_tag = "some_value"
```

The injected content will be stored in the *conf.d/env_datakit_inputs.conf* file of the container.

## Environments about DataKit main configure {#using-k8-env}

In Kubernetes, DataKit no longer uses *datkait.conf* for configuration and can only use environment variables. In the DaemonSet mode, DataKit supports multiple environment variable configurations.

- The approximate format in `datakit.yaml` is

```yaml
spec:
  containers:
    - env
    - name: ENV_XXX
      value: YYY
    - name: ENV_OTHER_XXX
      value: YYY
```

- The approximate format in Helm values.yaml is

```yaml
  extraEnvs: 
    - name: "ENV_XXX"
      value: "YYY"
    - name: "ENV_OTHER_XXX"
      value: "YYY"    
```

### Description of Environment Variable Type {#env-types}

The values of the following environment variables are divided into the following data types:

- string: string type
- JSON: some of the more complex configurations that require setting environment variables in the form of a JSON string
- bool: switch type. Given **any non-empty string** , this function is turned on. It is recommended to use `"on"` as its value when turned on. If it is not opened, it must be deleted or commented out.
- string-list: a string separated by an English comma, commonly used to represent a list
- duration: a string representation of the length of time, such as `10s` for 10 seconds, where the unit supports h/m/s/ms/us/ns. **Don't give a negative value**.
- int: integer type
- float: floating point type

For string/bool/string-list/duration, it is recommended to use double quotation marks to avoid possible problems caused by k8s parsing yaml.

### Most Commonly Used Environment Variables {#env-common}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envCommon 0}}
<!-- markdownlint-enable MD046 -->

<!-- markdownlint-disable MD046 -->
???+ note "Distinguish between *global host tag*  and *global election tag*"

    `ENV_GLOBAL_HOST_TAGS` is used to specify host class global tags whose values generally follow host transitions, such as host name and host IP. Of course, other tags that do not follow the host changes can also be added. All collectors of non-elective classes are taken by default with the tag specified in `ENV_GLOBAL_HOST_TAGS`.
    
    And `ENV_GLOBAL_ELECTION_TAGS` recommends adding only tags that do not change with host switching, such as cluster name, project name, etc. For [election collector](election.md#inputs), only the tag specified in `ENV_GLOBAL_ELECTION_TAGS` will be added, not the tag specified in `ENV_GLOBAL_HOST_TAGS`.
    
    Whether it is a host class global tag or an environment class global tag, if there is already a corresponding tag in the original data, the existing tag will not be appended, and we think that the tag in the original data should be used.

#### `ENV_GLOBAL_HOST_TAGS` {#env-node-label}

In a Kubernetes DaemonSet deployment, use `ENV_GLOBAL_HOST_TAGS` to set a global host tag from a label on the Node that runs the DataKit Pod. Use the following format:

```text
<tag-key>=__k8s_node_label:<node-label-key>
```

`<tag-key>` is the tag name written to collected data, and `<node-label-key>` is the Kubernetes Node label to read.

For example, suppose the current Node has the label `cloud.google.com/gke-nodepool=pool-a`, and you want to add the global host tag `node_pool=pool-a`.

When deploying with the official *datakit.yaml*, update the existing `ENV_GLOBAL_HOST_TAGS` entry:

```yaml
env:
  - name: ENV_GLOBAL_HOST_TAGS
    value: "host=__datakit_hostname,host_ip=__datakit_ip,node_pool=__k8s_node_label:cloud.google.com/gke-nodepool"
```

When deploying with Helm, add the following to *values.yaml*:

```yaml
extraEnvs:
  - name: ENV_GLOBAL_HOST_TAGS
    value: "host=__datakit_hostname,host_ip=__datakit_ip,node_pool=__k8s_node_label:cloud.google.com/gke-nodepool"
```

`ENV_GLOBAL_HOST_TAGS` takes precedence over the deprecated `ENV_GLOBAL_TAGS` variable emitted by the Helm chart.

At startup, DataKit queries the Node identified by `ENV_K8S_NODE_NAME` and resolves the configuration above to the global host tag `node_pool=pool-a`. `__k8s_node_label` resolves global host tags and cannot be used in `ENV_GLOBAL_ELECTION_TAGS`.

The official *datakit.yaml* and Helm chart already inject `ENV_K8S_NODE_NAME` and grant the DataKit ServiceAccount permission to read Nodes. Custom deployment manifests must provide both.

The placeholder is resolved only when DataKit starts. Restart DataKit after the Node label changes. If the label is missing or empty, or if DataKit cannot query the Node, DataKit omits the tag derived from the placeholder and writes a warning to the log.

???+ note "About Protect Mode(`ENV_DISABLE_PROTECT_MODE`)"

    Once protected mode is disabled, some dangerous configuration parameters can be set, and DataKit will accept any configuration parameters. These parameters may cause some DataKit functions to be abnormal or affect the collection function of the collector. For example, if the HTTP sending body is too small, the data upload function will be affected. And the collection frequency of some collectors set too high, which may affect the entities(for example MySQL) to be collected.
<!-- markdownlint-enable MD046 -->

<!--
### Point Pool Environments {#env-pointpool}

[:octicons-tag-24: Version-1.28.0](changelog.md#cl-1.28.0) ·
[:octicons-beaker-24: Experimental](index.md#experimental)
-->


### Dataway {#env-dataway}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envDataway 0}}
<!-- markdownlint-enable MD046 -->

#### Use a Secret for DataWay {#env-dataway-secret}

When installing with Kubernetes YAML, the container can obtain `ENV_DATAWAY` from a Secret in the same namespace. For Helm installations, see [Helm DataWay configuration](datakit-helm.md#helm-dataway).

First ensure that the DataKit namespace exists. If you have not prepared a Secret, save the following as *dataway-secret.yaml*, replace the namespace, URL, and token, and create it. `stringData` accepts the original string without manual Base64 encoding. This file contains credentials and must be stored securely.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: datakit-dataway
  namespace: datakit
type: Opaque
stringData:
  url: "https://openway.<<<custom_key.brand_main_domain>>>?token=<YOUR-TOKEN>"
```

```shell
kubectl apply -f dataway-secret.yaml
```

In the downloaded *datakit.yaml*, replace the DataKit container's existing `ENV_DATAWAY` entry with the following reference, keeping the other environment variables:

```yaml
- name: ENV_DATAWAY
  valueFrom:
    secretKeyRef:
      name: datakit-dataway
      key: url
```

If another system already manages the Secret, reference its name and key directly. The key can have any name, but its value must be the complete DataWay URL, including the token. If the Secret or key is missing, the container waits until it is available before starting.

Apply the changes with `kubectl apply -f datakit.yaml`. After subsequent Secret updates, restart the corresponding workload to update environment variables in its containers.

### Logging {#env-log}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envLog 0}}
<!-- markdownlint-enable MD046 -->

### Election {#env-elect}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envElect 0}}
<!-- markdownlint-enable MD046 -->

### HTTP/API {#env-http-api}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envHTTPAPI 0}}
<!-- markdownlint-enable MD046 -->

### Confd {#env-confd}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envConfd 0}}
<!-- markdownlint-enable MD046 -->

### Git {#env-git}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envGit 0}}
<!-- markdownlint-enable MD046 -->

### Sinker {#env-sinker}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envSinker 0}}
<!-- markdownlint-enable MD046 -->

### IO {#env-io}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envIO 0}}
<!-- markdownlint-enable MD046 -->

<!-- markdownlint-disable MD046 -->
???+ note "Buffer size"

    `ENV_IO_MAX_CACHE_COUNT` controls the number of data points buffered before sending a batch. Increasing it may improve throughput but increases memory usage and waiting time. Decreasing it reduces buffer memory usage but may reduce throughput.
<!-- markdownlint-enable MD046 -->

`ENV_IO_FILTERS` is a JSON string, as shown below:

```json
{
  "logging":[
      "{ source = 'datakit' and ( host in ['ubt-dev-01', 'tanb-ubt-dev-test'] )}",
      "{ source = 'abc' and ( host in ['ubt-dev-02', 'tanb-ubt-dev-test-1'] )}"
  ],

  "metric":[
      "{ measurement in in ['datakit', 'redis_client'] )}"
  ],
}
```

### DCA {#env-dca}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envDca 0}}
<!-- markdownlint-enable MD046 -->

### Refer Table {#env-reftab}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envRefta 0}}
<!-- markdownlint-enable MD046 -->

### Recorder {#env-recorder}

[:octicons-tag-24: Version-1.22.0](changelog.md#cl-1.22.0)

For more info about recorder, see [here](datakit-tools-how-to.md#record-and-replay).

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envRecorder 0}}
<!-- markdownlint-enable MD046 -->

### Remote Job {#remote_job}

[:octicons-tag-24: Version-1.63.0](changelog.md#cl-1.63.0)

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.remote_job 0}}
<!-- markdownlint-enable MD046 -->

### Others {#env-others}

<!-- markdownlint-disable MD046 -->
{{ CodeBlock .NonInputENVSample.envOthers 0}}
<!-- markdownlint-enable MD046 -->

### Special Environments {#env-special}

#### `ENV_K8S_NODE_NAME` {#env_k8s_node_name}

When the k8s node name is different from its corresponding host name, the k8s node name can be replaced by the default collected host name, and the environment variable can be added in *datakit.yaml*:

In the regular Kubernetes DaemonSet mode, the container input and the Kubernetes Prometheus input with `node_local = true` also use this value to scope Pod LIST/WATCH requests to the local node. If neither this variable nor the legacy-compatible `NODE_NAME` variable is set, the input refuses to start because it cannot determine the local node.

> This configuration is included by default in `datakit.yaml` version  [1.2.19](changelog.md#cl-1.2.19). If you upgrade directly from the old version of yaml, you need to make the following manual changes to *datakit.yaml*.

```yaml
- env:
    - name: ENV_K8S_NODE_NAME
        valueFrom:
            fieldRef:
                apiVersion: v1
                fieldPath: spec.nodeName
```

#### ENV_K8s_CLUSTER_NODE_NAME {#env-rename-node}

[:octicons-tag-24: Version-1.36.0](changelog.md#cl-1.36.0)

When multiple clusters share a workspace and contain nodes with identical names, the `ENV_K8S_CLUSTER_NODE_NAME` environment variable can be used to manually customize the collected node name. During deployment, add a new configuration section **after** the `ENV_K8S_NODE_NAME` section in your `datakit.yaml` file:

```yaml
- name: ENV_K8S_CLUSTER_NODE_NAME
  value: cluster_a_$(ENV_K8S_NODE_NAME) # Ensure that ENV_K8S_NODE_NAME is defined beforehand
```

This configuration appends `cluster_a_` to the original hostname, effectively creating a unique identifier for nodes in this cluster. As a result, the `host` tag associated with metrics such as logs, processes, CPU usage, and memory will also be prefixed with `cluster_a_`, enabling better data organization and filtering.

<!-- markdownlint-disable MD046 -->
???+ note

    GKE Autopilot Cloud API mode does not support `ENV_K8S_CLUSTER_NODE_NAME`. In this mode, a Deployment collects cluster-wide container data through Cloud APIs, and the `host` tag on container metrics, objects, and logs is taken from the original GKE Node name of each Pod.
<!-- markdownlint-enable MD046 -->

<!-- markdownlint-disable MD013 -->
### Collector-specific Environment Variable {#inputs-envs}
<!-- markdownlint-enable MD013 -->

Some collectors support external injection of environment variables to adjust the default configuration of the collector itself. See each specific collector document for details.

## Extended Readings {#more-readings}

<font size=3>
<div class="grid cards" markdown>
- [<font color="coral"> :fontawesome-solid-arrow-right-long: &nbsp; <u>DataKit election</u></font>](election.md)
</div>
<div class="grid cards" markdown>
- [<font color="coral"> :fontawesome-solid-arrow-right-long: &nbsp; <u>Various configurations for DataKit</u></font>](k8s-config-how-to.md)
</div>
</font>
