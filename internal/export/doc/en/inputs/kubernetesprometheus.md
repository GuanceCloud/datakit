---
title     : 'Kubernetes Prometheus Discovery'
summary   : 'Auto discovery and collecting Prometheus exported metrics among Kubernetes'
tagsGroup: 'Infrastructure'
tags:
  - 'KUBERNETES'
  - 'METRICS'
__int_icon: 'icon/kubernetes'
---

[:octicons-tag-24: Version-1.34.0](../datakit/changelog.md#cl-1.34.0)

## Overview {#overview}

KubernetesPrometheus is a collector designed specifically for Kubernetes applications. It automatically discovers Prometheus services based on custom configurations and greatly simplifies the usage process.

This collector requires a certain level of familiarity with Kubernetes, such as the ability to inspect attributes of resources like Services and Pods using `kubectl` commands.

A brief description of how this collector operates helps in better understanding and utilizing it. KubernetesPrometheus is implemented in the following steps:

1. Registers event notification mechanisms with the Kubernetes API server to promptly receive notifications about the creation, updating, and deletion of various resources.
1. Upon the creation of a resource (e.g., Pod), KubernetesPrometheus receives a notification and decides whether to collect data from that Pod based on configuration files.
1. If the Pod meets the criteria, it identifies the corresponding attributes of the Pod (e.g., Port) using placeholders in the configuration file and constructs an access URL.
1. KubernetesPrometheus accesses this URL, parses the data, and adds tags.
1. If the Pod undergoes updates or is deleted, the KubernetesPrometheus collector stops collecting data from the Pod and decides whether to initiate new collection based on specific conditions.

### Configuration Description {#input-config-added}

- The following is a basic configuration with only 2 configuration items—choosing the discovered target as Pod and specifying the target Port. It enables Prometheus data collection for all Pods, even if they do not export Prometheus data:

```yaml
[[inputs.kubernetesprometheus.instances]]
  role       = "pod"
  port       = "__kubernetes_pod_container_nginx_port_metrics_number"
```

- Adding to the above configuration, it no longer collects data from all Pods, but rather targets a specific type of Pod based on Namespace and Selector. As shown in the configuration, it now only collects data from Pods in the `middleware` Namespace with a Label `app=nginx`:

```yaml
[[inputs.kubernetesprometheus.instances]]
  role       = "pod"
  namespaces = ["middleware"]
  selector   = "app=nginx"

  port       = "__kubernetes_pod_container_nginx_port_metrics_number"
```

- Further enhancing the configuration, this time adding some labels. The label values are dynamic and based on the attributes of the target Pod. Four labels are added here:

```yaml
[[inputs.kubernetesprometheus.instances]]
  role       = "pod"
  namespaces = ["middleware"]
  selector   = "app=nginx"

  port       = "__kubernetes_pod_container_nginx_port_metrics_number"

  [inputs.kubernetesprometheus.instances.custom]
    [inputs.kubernetesprometheus.instances.custom.tags]
      instance         = "__kubernetes_mate_instance"
      host             = "__kubernetes_mate_host"
      pod_name         = "__kubernetes_pod_name"
      pod_namespace    = "__kubernetes_pod_namespace"
```

- If the Prometheus service of the target Pod uses HTTPS, additional authentication certificate configuration is required. These certificates have already been mounted into the DataKit container in advance:

```yaml
[[inputs.kubernetesprometheus.instances]]
  role       = "pod"
  namespaces = ["middleware"]
  selector   = "app=nginx"

  scheme     = "https"
  port       = "__kubernetes_pod_container_nginx_port_metrics_number"

  [inputs.kubernetesprometheus.instances.custom]
    [inputs.kubernetesprometheus.instances.custom.tags]
      instance         = "__kubernetes_mate_instance"
      host             = "__kubernetes_mate_host"
      pod_name         = "__kubernetes_pod_name"
      pod_namespace    = "__kubernetes_pod_namespace"

  [inputs.kubernetesprometheus.instances.auth]
    [inputs.kubernetesprometheus.instances.auth.tls_config]
      insecure_skip_verify = false
      ca_certs = ["/opt/nginx/ca.crt"]
      cert     = "/opt/nginx/peer.crt"
      cert_key = "/opt/nginx/peer.key"
```

- Finally, here is a complete configuration that includes all the configuration items:

```yaml
[[inputs.kubernetesprometheus.instances]]
  role       = "pod"
  namespaces = ["middleware"]
  selector   = "app=nginx"

  scrape     = "true"
  scheme     = "http"
  port       = "__kubernetes_pod_container_nginx_port_metrics_number"
  path       = "/metrics"
  params     = ""

  [inputs.kubernetesprometheus.instances.custom]
    measurement        = "pod-nginx"
    job_as_measurement = false
    [inputs.kubernetesprometheus.instances.custom.tags]
      instance         = "__kubernetes_mate_instance"
      host             = "__kubernetes_mate_host"
      pod_name         = "__kubernetes_pod_name"
      pod_namespace    = "__kubernetes_pod_namespace"

  [inputs.kubernetesprometheus.instances.auth]
    bearer_token_file      = "/var/run/secrets/kubernetes.io/serviceaccount/token"
    [inputs.kubernetesprometheus.instances.auth.tls_config]
      insecure_skip_verify = false
      ca_certs = ["/opt/nginx/ca.crt"]
      cert     = "/opt/nginx/peer.crt"
      cert_key = "/opt/nginx/peer.key"
```

Additionally, there is a type of global configuration, which is the highest-level configuration, mainly responsible for enabling or disabling certain features, and add labels to all instances:

```yaml
[inputs.kubernetesprometheus]
  node_local      = true   # Whether to enable NodeLocal mode, distributing the collection across nodes
  scrape_interval = "30s"  # Set scrape interval, default 30 seconds
  keep_exist_metric_name = true # If the keep_exist_metric_name is true, keep the raw value for field names.

  enable_discovery_of_prometheus_pod_annotations     = false  # Whether to enable config for Pod Annotations
  enable_discovery_of_prometheus_service_annotations = false  # Whether to enable config for Service Annotations
  enable_discovery_of_prometheus_pod_monitors        = false  # Whether to enable CRD for Pod Monitors of Prometheus
  enable_discovery_of_prometheus_service_monitors    = false  # Whether to enable CRD for Service Monitors of Prometheus

  [inputs.kubernetesprometheus.global_tags]
    instance = "__kubernetes_mate_instance"
    host     = "__kubernetes_mate_host"

  [[inputs.kubernetesprometheus.instances]]
  # ..other
```

`global_tags` will add tags to all instances. Only two placeholders are supported: `__kubernetes_mate_instance` and `__kubernetes_mate_host`. Please refer to the following text for specific functionality.

After PodMonitor or ServiceMonitor discovery is enabled, DataKit dynamically handles Monitor creation, updates, and deletion. The recommended RBAC permissions for `podmonitors` and `servicemonitors` are `get`, `list`, and `watch`. If an older deployment does not grant `watch`, DataKit automatically falls back to periodic `list` operations. Collection continues, but configuration changes may take up to about 20 seconds to take effect. See [Kubernetes Prometheus CRD](kubernetes-prometheus-operator-crd.md) for complete configuration and RBAC examples.

```markdown
<!-- markdownlint-disable MD046 -->
???+ info

  There is no need to manually configure the IP address; the collector will use default IPs as follows:

  - `node` uses InternalIP
  - `Pod` uses Pod IP
  - `Service` uses the IP addresses of corresponding Endpoints (multiple)
  - `Endpoints` uses the corresponding Address IPs (multiple)

  Additionally, ensure that ports are not bound to the loopback address to allow external access.
<!-- markdownlint-enable MD046 -->
```

Assuming the Pod IP is `172.16.10.10` and the metrics port for the nginx container is 9090.

The KubernetesPrometheus collector will ultimately create a target address `http://172.16.10.10:9090/metrics` for Prometheus scraping. After parsing the data, it will add labels `pod_name` and `pod_namespace`, with the metric set named `pod-nginx`.

If another Pod exists that also matches the namespace and selector configurations, it will also be collected.

## Configuration Details {#input-config}

The KubernetesPrometheus collector primarily uses placeholders for configuration, retaining only essential settings necessary for data collection (e.g., port, path). Below is an explanation of each configuration item.

Using the configuration example provided:

### Main Configuration {#input-config-main}

| Configuration Item | Required | Default Value | Description                                                                                                                                                                                                                           | Placeholder Supported |
| ------------------ | -------- | ------------- | -----------------------------------------------------------------------------------------------------------                                                                                                                           | --------------------- |
| `role`             | Yes      | None          | Specifies the type of resource to collect, which can only be `node`, `pod`, `service`, or `endpoints`.                                                                                                                                | No                    |
| `namespace`        | No       | None          | Limits the namespace of the resource. It's an array and supports multiple entries, e.g., `["kube-system", "testing"]`.                                                                                                                | No                    |
| `selector`         | No       | None          | Labels for querying and filtering, allowing for precise selection. Format: `'=', '==', '!='`, e.g., `key1=value1,key2=value2`. It also supports the Glob patterns. See [below](kubernetesprometheus.md#selector-example) for details. | No                    |
| `scrape`           | No       | `"true"`      | Determines whether to perform scraping. Set to empty string or `"true"` for scraping, otherwise no scraping.                                                                                                                          | Yes                   |
| `scheme`           | No       | `"http"`      | Default is `http`. Use `https` if scraping requires certificates.                                                                                                                                                                     | Yes                   |
| `port`             | Yes      | None          | Port of the target address, requires manual configuration.                                                                                                                                                                            | Yes                   |
| `path`             | No       | "/metrics"    | HTTP access path, default is `/metrics`.                                                                                                                                                                                              | Yes                   |
| `params`           | No       | None          | HTTP access parameters as a string, e.g., `name=nginx&package=middleware`.                                                                                                                                                            | No                    |

> `selector` is commonly used in `kubectl` commands. For example, to find Pods with labels `tier=control-plane` and `component=kube-controller-manager`, use:
    `$ kubectl get pod --selector tier=control-plane,component=kube-controller-manager`
    The `--selector` parameter functions similarly to the `selector` configuration item. For more details, refer to the [official documentation](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/){:target="_blank"}.

### Add HTTP Headers {#input-config-http-headers}

Allow configuring multiple Key/Value pairs and adding them in the HTTP request. For example:

```yaml
  [inputs.kubernetesprometheus.instances]
    # other..
    [inputs.kubernetesprometheus.instances.http_headers]
      "Authorization" = "Bearer XXXXX"
      "X-testing-key" = "value"
```


### Custom Configuration {#input-config-custom}

| Configuration Item     | Required | Default Value                                      | Description                                                                                            |
| ---------------------- | -------- | ----------------------------------                 | ---------------------------------------------------------------------------                            |
| `measurement`          | No       | Split by the first underscore in metric field name | Configures the name of the metric set.                                                                 |
| `job_as_measurement`   | No       | false                                              | Whether to use the `job` label value from data as the metric set name.                                 |
| `tags`                 | No       | None                                               | Adds tags; note that keys do not support placeholders, values support placeholders as described later. |

<!-- markdownlint-disable MD046 -->
???+ info

    The KubernetesPrometheus collector will add DataKit's `global_tags`[:octicons-tag-24: Version-1.65.1](../datakit/changelog.md#cl-1.65.1).
<!-- markdownlint-enable MD046 -->

### Permissions and Authentication {#input-config-auth}

- `bearer_token_file`: Configures the path to the token file, typically used together with `insecure_skip_verify`.
- `tls_config`: Configures certificate-related settings. Sub-configuration items include `insecure_skip_verify`, `ca_certs`, `cert`, and `cert_key`. Note that `ca_certs` is configured as an array.

## Placeholder Explanation {#placeholders}

Placeholders are a crucial part of the entire collection scheme. They are strings that point to specific properties of resources.

There are two main types of placeholders: "Match" and "Regex":

- Match, such as `__kubernetes_pod_name`, uniquely points to the Pod Name, providing straightforward clarity.
- Regex is used to configure custom resource names. In the following text, `%s` is used as a placeholder. For example, if a Pod has a label `app=nginx` and you need to extract `nginx` as a tag, configure it as follows:

```yaml
    [inputs.kubernetesprometheus.instances.custom.tags]
      app = "__kubernetes_pod_label_app"
```

Why is this step necessary?

This step is necessary because the value of this label is not fixed and can vary depending on the Pod. For example, one Pod might have `app=nginx`, while another Pod might have `app=redis`. If you want to use the same configuration to collect data from both Pods, you need to differentiate them based on their labels. This configuration method allows you to achieve that.

Placeholders are primarily used for selecting `annotations` and `labels`, and are also used for configuring ports. For example, if a Pod has a container named nginx with a port named `metrics`, you can specify it as `__kubernetes_pod_container_nginx_port_metrics_number` when collecting data from that port.

Below are the global placeholders and placeholders supported by various resources (`node`, `pod`, `service`, `endpoints`).

### Global Placeholders {#placeholders-global}

Global placeholders are common across all Roles and are often used to specify certain special tags.

<!-- markdownlint-disable MD049 -->
| Name                       | Description                                                                                                                | Usage Scope                                                                                  |
| -----------                | -----------                                                                                                                | -----                                                                                        |
| `__kubernetes_mate_instance` | The instance of the target for collection, i.e., `IP:PORT`                                                                 | Supported only in `global_tags/custom.tags`, e.g., `instance = "__kubernetes_mate_instance"` |
| `__kubernetes_mate_host`     | The host of the target for collection, i.e., `IP`. If the value is `localhost` or a loopback address, it will not be added | Supported only in `global_tags/custom.tags`, e.g., `host = "__kubernetes_mate_host"`         |
<!-- markdownlint-enable MD049 -->

### Node Role {#placeholders-node}

The collection address for these resources is the InternalIP, corresponding to [JSONPath](https://kubernetes.io/zh-cn/docs/reference/kubectl/jsonpath/){:target="_blank"} `.status.addresses[*].address ("type" is "InternalIP")`.

<!-- markdownlint-disable MD049 -->
| Name                                      | Description                        | Corresponding JSONPath                                |
| -----------                               | -----------                        | -----                                                 |
| `__kubernetes_node_name`                  | Node name                          | `.metadata.name`                                      |
| `__kubernetes_node_label_%s`              | Node label                         | `.metadata.labels['%s']`                              |
| `__kubernetes_node_annotation_%s`         | Node annotation                    | `.metadata.annotations['%s']`                         |
| `__kubernetes_node_address_Hostname`      | Node hostname                      | `.status.addresses[*].address` ("type" is "Hostname") |
| `__kubernetes_node_kubelet_endpoint_port` | Node's kubelet port, usually 10250 | `.status.daemonEndpoints.kubeletEndpoint.Port`        |
<!-- markdownlint-enable MD049 -->

### Pod Role {#placeholders-pod}

The collection address for these resources is the PodIP, corresponding to JSONPath `.status.podIP`.

<!-- markdownlint-disable MD049 -->
| Name                                           | Description                                                                                                                                                      | Corresponding JSONPath                                               |
| -----------                                    | -----------                                                                                                                                                      | -----                                                                |
| `__kubernetes_pod_name`                        | Pod name                                                                                                                                                         | `.metadata.name`                                                     |
| `__kubernetes_pod_namespace`                   | Pod namespace                                                                                                                                                    | `.metadata.namespace`                                                |
| `__kubernetes_pod_label_%s`                    | Pod label, for example, `_kubernetes_pod_label_app`                                                                                                              | `.metadata.labels['%s']`                                             |
| `__kubernetes_pod_annotation_%s`               | Pod annotation, for example, `_kubernetes_pod_annotation_prometheus.io/port`                                                                                     | `.metadata.annotations['%s']`                                        |
| `__kubernetes_pod_node_name`                   | Node where the Pod is located                                                                                                                                    | `.spec.nodeName`                                                     |
| `__kubernetes_pod_container_%s_port_%s_number` | Specific port of a specific container, for example, `__kubernetes_pod_container_nginx_port_metrics_number` refers to the `metrics` port of the `nginx` container | `.spec.containers[*].ports[*].containerPort` (`"name"` equal `"%s"`) |
<!-- markdownlint-enable MD049 -->

For example, for `__kubernetes_pod_container_%s_port_%s_number`:

Suppose there is a Pod named nginx with 2 containers, nginx and logfwd. If you want to collect data from port 8080 of the nginx container (assuming the port is named `metrics` in the configuration), you can configure it as:

`__kubernetes_pod_container_nginx_port_metrics_number` (note how `nginx` and `metrics` replace `%s`).

### Service Role {#placeholders-service}

Since Service resources do not have an IP property, the corresponding Endpoints Address IP property is used (which can have multiple values), with the JSONPath being `.subsets[*].addresses[*].ip`.

<!-- markdownlint-disable MD049 -->
| Name                                        | Description                                                                                                                             | Corresponding JSONPath                                    |
| -----------                                 | -----------                                                                                                                             | -----                                                     |
| `__kubernetes_service_name`                 | Service name                                                                                                                            | `.metadata.name`                                          |
| `__kubernetes_service_namespace`            | Service namespace                                                                                                                       | `.metadata.namespace`                                     |
| `__kubernetes_service_label_%s`             | Service label                                                                                                                           | `.metadata.labels['%s']`                                  |
| `__kubernetes_service_annotation_%s`        | Service annotation                                                                                                                      | `.metadata.annotations['%s']`                             |
| `__kubernetes_service_port_%s_port`         | Specific port (rarely used, as targetPort is mostly used in most scenarios)                                                             | `.spec.ports[*].port` (`"name"` equal `"%s"`)             |
| `__kubernetes_service_port_%s_targetport`   | Specific targetPort                                                                                                                     | `.spec.ports[*].targetPort (`"name"` equal `"%s"`)        |
| `__kubernetes_service_target_kind`          | Services do not have a direct target, this refers to the `targetRef` of the corresponding endpoints, specifically its `kind` field      | `Endpoints: .subsets[*].addresses[*].targetRef.kind`      |
| `__kubernetes_service_target_name`          | Services do not have a direct target, this refers to the `targetRef` of the corresponding endpoints, specifically its `name` field      | `Endpoints: .subsets[*].addresses[*].targetRef.name`      |
| `__kubernetes_service_target_namespace`     | Services do not have a direct target, this refers to the `targetRef` of the corresponding endpoints, specifically its `namespace` field | `Endpoints: .subsets[*].addresses[*].targetRef.namespace` |
| `__kubernetes_service_target_pod_name`      | Deprecated, please use `__kubernetes_service_target_name`                                                                               | `Endpoints: .subsets[*].addresses[*].targetRef.name`      |
| `__kubernetes_service_target_pod_namespace` | Deprecated, please use `__kubernetes_service_target_namespace`                                                                          | `Endpoints: .subsets[*].addresses[*].targetRef.namespace` |
<!-- markdownlint-enable MD049 -->

### Endpoints Role {#placeholders-endpoints}

The collection address for these types of resources is the Address IP (which can have multiple values), with the corresponding JSONPath being `.subsets[*].addresses[*].ip`.

<!-- markdownlint-disable MD049 -->
 | Name                                                  | Description                                                                 | Corresponding JSONPath                              |
 | -----------                                           | -----------                                                                 | -----                                               |
 | `__kubernetes_endpoints_name`                         | Endpoints name                                                              | `.metadata.name`                                    |
 | `__kubernetes_endpoints_namespace`                    | Endpoints namespace                                                         | `.metadata.namespace`                               |
 | `__kubernetes_endpoints_label_%s`                     | Endpoints label                                                             | `.metadata.labels['%s']`                            |
 | `__kubernetes_endpoints_annotation_%s`                | Endpoints annotation                                                        | `.metadata.annotations['%s']`                       |
 | `__kubernetes_endpoints_address_node_name`            | Node name of Endpoints Address                                              | `.subsets[*].addresses[*].nodeName`                 |
 | `__kubernetes_endpoints_address_target_kind`          | `kind` field of targetRef                                                   | `.subsets[*].addresses[*].targetRef.kind`           |
 | `__kubernetes_endpoints_address_target_name`          | `name` field of targetRef                                                   | `.subsets[*].addresses[*].targetRef.name`           |
 | `__kubernetes_endpoints_address_target_namespace`     | `namespace` field of targetRef                                              | `.subsets[*].addresses[*].targetRef.namespace`      |
 | `__kubernetes_endpoints_address_target_pod_name`      | Deprecated, please use `__kubernetes_endpoints_address_target_name`         | `.subsets[*].addresses[*].targetRef.name`           |
 | `__kubernetes_endpoints_address_target_pod_namespace` | Deprecated, please use `__kubernetes_endpoints_address_target_namespace`    | `.subsets[*].addresses[*].targetRef.namespace`      |
 | `__kubernetes_endpoints_port_%s_number`               | Specifies the port name, e.g., `__kubernetes_endpoints_port_metrics_number` | `.subsets[*].ports[*].port` (`"name"` equal `"%s"`) |
<!-- markdownlint-enable MD049 -->

## Example {#example}

The following example will create a Service and Deployment, using KubernetesPrometheus to collect metrics from the corresponding Pods. The steps are as follows:

1. Create Service and Deployment

```yaml
apiVersion: v1
kind: Service
metadata:
  name: prom-svc
  namespace: testing
  labels:
    app.kubernetes.io/name: prom
spec:
  selector:
    app.kubernetes.io/name: prom
  ports:
  - name: metrics
    protocol: TCP
    port: 8080
    targetPort: 30001
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: prom-server
  namespace: testing
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: prom
  replicas: 1
  template:
    metadata:
      labels:
        app.kubernetes.io/name: prom
    spec:
      containers:
      - name: prom-server
        image: pubrepo.<<<custom_key.brand_main_domain>>>/datakit-dev/prom-server:v2
        imagePullPolicy: IfNotPresent
        env:
        - name: ENV_PORT
          value: "30001"
        - name: ENV_NAME
          value: "promhttp"
        ports:
        - name: metrics
          containerPort: 30001
```

1. Create ConfigMap and KubernetesPrometheus Configuration

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: datakit-conf
  namespace: datakit
data:
    kubernetesprometheus.conf: |-
      [inputs.kubernetesprometheus]
        [[inputs.kubernetesprometheus.instances]]
          role       = "service"
          namespaces = ["testing"]
          selector   = "app.kubernetes.io/name=prom"

          scrape     = "true"
          scheme     = "http"
          port       = "__kubernetes_service_port_metrics_targetport"
          path       = "/metrics"
          params     = ""

          [inputs.kubernetesprometheus.instances.custom]
            measurement        = "prom-svc"
            job_as_measurement = false
            [inputs.kubernetesprometheus.instances.custom.tags]
              svc_name      = "__kubernetes_service_name"
              pod_name      = "__kubernetes_service_target_name"
              pod_namespace = "__kubernetes_service_target_namespace"
```

1. Apply the `kubernetesprometheus.conf` file in `datakit.yaml`.

``` yaml
        # ..other..
        volumeMounts:
        - mountPath: /usr/local/datakit/conf.d/kubernetesprometheus/kubernetesprometheus.conf
          name: datakit-conf
          subPath: kubernetesprometheus.conf
          readOnly: true
```

1. Finally, start `DataKit`. In the logs, you should see the message `create prom url xxxxx for testing/prom-svc`, and you should be able to observe the `prom-svc` metrics set on the <<<custom_key.brand_name>>> page.

---

<!-- markdownlint-disable MD013 -->
## Auto-Discovery of Prometheus Metrics via Pod/Service Annotations {#auto-discovery-metrics-with-prometheus}
<!-- markdownlint-enable MD013 -->

By adding specific annotations to Pods or Services, DataKit can automatically discover and collect Prometheus metrics. This mechanism automatically constructs HTTP URL endpoints and creates corresponding Prometheus metric collection tasks.

### Configuration {#configuration}

Enable the auto-discovery feature for Pods and Services using the following parameters in the DataKit collector configuration:

```toml
# Enable Pod Annotations auto-discovery
enable_discovery_of_prometheus_pod_annotations = true
# Enable Service Annotations auto-discovery
enable_discovery_of_prometheus_service_annotations = true
```

### Example {#auto-discovery-metrics-with-prometheus-example}

The following example demonstrates how to configure metric auto-discovery through Service Annotations:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: nginx
  namespace: ns-testing
  labels:
    app.kubernetes.io/name: proxy
spec:
  containers:
  - name: nginx
    image: nginx:stable
    ports:
      - containerPort: 80
        name: http-web-svc

---
apiVersion: v1
kind: Service
metadata:
  name: nginx-service
  namespace: ns-testing
  annotations:
    prometheus.io/scrape: "true"      # Enable metric collection
    prometheus.io/port: "80"          # Metrics port
    prometheus.io/scheme: "http"      # Protocol (optional)
    prometheus.io/path: "/metrics"    # Metrics path (optional)
    prometheus.io/param_measurement: "nginx_metrics"  # Measurement name (optional)
    prometheus.io/param_tags: "service_type=web,version=1.0"  # Custom tags (optional)
spec:
  selector:
    app.kubernetes.io/name: proxy
  ports:
  - name: name-of-service-port
    protocol: TCP
    port: 8080
    targetPort: http-web-svc
```

### Annotations Parameters {#annotations-parameters}

DataKit supports the following annotation parameters:

| Annotation                        | Required   | Default        | Description                                                          |
| ------------                      | ---------- | --------       | ------                                                               |
| `prometheus.io/scrape`            | Yes        | -              | Must be set to `"true"` to enable collection                         |
| `prometheus.io/port`              | Yes        | -              | Port number where metrics are exposed (must exist in Pod definition) |
| `prometheus.io/scheme`            | No         | `http`         | Protocol: `http` or `https`                                          |
| `prometheus.io/path`              | No         | `/metrics`     | Metrics endpoint path                                                |
| `prometheus.io/param_measurement` | No         | Auto-generated | Custom measurement name                                              |
| `prometheus.io/param_tags`        | No         | -              | Custom tags, format: `tag1=value1,tag2=value2`                       |

### Target Description {#target-description}

- **Collection Target**: DataKit actually collects metrics from Pods (PodIP) matched by the Service, not the Service itself
- **Collection Interval**: Uses the globally configured `scrape_interval`, default is 30 seconds
- **Service Discovery**: Finds corresponding Pods through Service's `selector` for collection

### Measurement Naming Rules {#measurement-naming-rules}

Measurement names are determined by the following priority:

1. Manual Configuration (Highest Priority)
Explicitly specify measurement name through annotations:

```yaml
annotations:
  prometheus.io/param_measurement: "custom_metric_set"
```

1. Prometheus CRDs Configuration
When using PodMonitor/ServiceMonitor CRDs, specify via `params`:

```yaml
params:
  measurement:
    - "new_measurement"
```

1. Auto-generated (Default Behavior)
Uses the part before the first underscore in the metric name as the measurement name:

- Original metric: `promhttp_metric_handler_errors_total`
- Measurement name: `promhttp`
- Field name: `metric_handler_errors_total`

**Preserve Original Field Name Option**:
To maintain the complete original Prometheus metric name, enable the following configuration:

```toml
# Configuration file method
keep_exist_metric_name = true
```

When enabled, the field name will remain as the complete `promhttp_metric_handler_errors_total`.

### Automatically Added Tags {#auto-added-tags}

DataKit automatically adds the following tags for resource positioning:

#### Service Collection Scenario {#service-collection-scenario}

- `namespace`: Namespace where the Pod resides
- `service_name`: Associated Service name
- `pod_name`: Name of the Pod being collected
- `instance`: Collection target address (PodIP:Port)
- `host`: Node hostname

#### Direct Pod Collection Scenario {#pod-collection-scenario}

- `namespace`: Namespace where the Pod resides
- `pod_name`: Name of the Pod being collected
- `instance`: Collection target address (PodIP:Port)
- `host`: Node hostname

### Notes {#notes}

1. **Port Verification**: The port specified by `prometheus.io/port` must be properly defined in the Pod container, otherwise collection will fail.
1. **Metric Overlap**: Avoid configuring the same measurement name in different annotations, as this may cause data overwriting.
1. **Performance Considerations**: Too many auto-discovery targets may impact DataKit performance; plan collection scope appropriately.
1. **Tag Conflicts**: If custom tags have the same name as system-auto-added tags, custom values will override system values.

---

## FAQ {#faq}

### Recording the UP Metric {#collector-up}

The `up` metric is an important built-in metric used to represent the health status of a target, primarily for monitoring whether the target is in a "healthy" running state. The Kubernetes Prometheus collector enables the `up` metric by default, providing real-time data on whether the target service is available.

The `up` metric belongs to the `collector` metric set and contains three label fields: `job`, `host`, and `instance`, as well as one key metric field `up`. The meanings of these fields are as follows:

- `job`: The name of the collection task. This label has two naming conventions:
    - Manually specified `measurement` in the Kubernetes Prometheus configuration, and the `measurement` is not empty. For example, `kube-etcd`.
    - Composed of the target service's Namespace and Name. For example, `middleware/etcd-abc`.
- `instance`: The instance of the collection target, represented as `IP:PORT`. For example, `172.16.10.10:9090`.
- `host`: The host of the collection target, which is the `IP` address of the target. If the value is `localhost` or a loopback address (e.g., `127.0.0.1`), this value will be an empty string.
- `up`: Represents the running status of the target.
    - When the value is `1`, it means the target is running and accessible (i.e., the target is "up").
    - When the value is `0`, it means the target is unavailable, usually indicating that the target is unreachable or has failed (i.e., the target is "down").

Additionally, the `up` metric set automatically adds DataKit's global `election_tags`.

### Selector Description and Examples {#selector-example}

The `selector` parameter is frequently used in `kubectl` commands. For example, to find Pods with labels containing `tier=control-plane` and `component=kube-controller-manager`, you can use the following command:

```shell
$ kubectl get pod -n kube-system  --selector tier=control-plane,component=kube-controller-manager
NAMESPACE     NAME                      READY   STATUS    RESTARTS   AGE
kube-system   kube-controller-manager   1/1     Running   0          15d
```

The `--selector` parameter serves the same purpose as the `selector` configuration option. For more usage details, please refer to the [official documentation](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/){:target="_blank"}.

In addition, DataKit extends the `selector` functionality to support **Glob matching patterns**. For details on writing Glob patterns, see the [Glob Pattern Documentation](https://developers.tetrascience.com/docs/common-glob-pattern#glob-pattern-syntax). Here are some examples:

[:octicons-tag-24: Version-1.65.1](../datakit/changelog.md#cl-1.65.1)

- **`selector="app=middleware*"`**: Matches any value starting with `middleware`, such as `middleware-etcd` or `middleware-coredns`.
- **`selector="app=middleware-{nginx,redis}"`**: Matches `middleware-nginx` and `middleware-redis`, equivalent to `app in (middleware-nginx, middleware-redis)`.
- **`selector="app=middleware-[123]"`**: Matches any of `middleware-1`, `middleware-2`, or `middleware-3`.

<!-- markdownlint-disable MD046 -->
???+ warning
    The Glob pattern syntax does not support the `!` exclusion operator. For example, `app=middleware-[!0123]` will result in an error during the parsing stage. This is because the `!` character is a reserved keyword in Selector syntax (e.g., for `app!=nginx`) and cannot be used in Glob patterns.
<!-- markdownlint-enable MD046 -->

### Bearer Token Authentication {#http-bearer-token}

Generally, using Bearer Token authentication requires two conditions: enabling `https` and setting `insecure_skip_verify` to `true`.

There are two ways to configure the Bearer Token:

- If the Token is a string, it can be manually added to `http_headers`, for example:

```yaml
    [inputs.kubernetesprometheus.instances.http_headers]
      "Authorization" = "Bearer XXXXX"
```

- If the Token is stored in a file, specify the file path in `bearer_token_file`, as shown in the example. The KubernetesPrometheus collector will automatically read the file contents and add it to the `Authorization` header. Note that if `Authorization` is manually configured in `http_headers`, the `bearer_token_file` setting will be ignored.

```yaml
    [inputs.kubernetesprometheus.instances.auth]
      bearer_token_file = "/var/run/secrets/kubernetes.io/serviceaccount/token"
```
