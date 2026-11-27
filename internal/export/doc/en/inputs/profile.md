---
title     : 'Profiling'
summary   : 'Collect application runtime performance data'
tagsGroup: 'Observability Tools'
tags:
  - 'METRICS'
  - 'PROFILE'
__int_icon: 'icon/profiling'
dashboard :
  - desc  : 'N/A'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---


{{.AvailableArchs}}

---

Profile supports collecting dynamic performance data of applications running in different language environments such as Java/Python, and helps users to view performance problems of CPU, memory and IO.

## Configuration {#config}

At present, DataKit collects profiling data in two ways:

- Push mode: the DataKit Profile service needs to be opened, and the client actively pushes data to the DataKit

- Pull method: currently only [Go](profile-go.md) support, need to manually configure relevant information

### DataKit Configuration {#datakit-config}
<!-- markdownlint-disable MD046 -->
=== "Host Installation"

    Go to the `conf.d/profile` directory under the DataKit installation directory, copy `profile.conf.sample` and name it `profile.conf`. The configuration file is described as follows:
    
    ```shell
    {{ CodeBlock .InputSample 4 }}
    ```
    
    Once configured, [restart DataKit](../datakit/datakit-service-how-to.md#manage-service).

=== "Kubernetes"

    The collector can now be turned on by [ConfigMap Injection Collector Configuration](../datakit/datakit-daemonset-deploy.md#configmap-setting).
<!-- markdownlint-enable MD046 -->

Kubernetes Go pprof discovery uploads bounded raw snapshots without local deltas or derived metrics. See [Pod auto-discovery](profile-go.md#kubernetes-discovery) and [large heap validation](profile-go.md#kubernetes-large-heap) for resource limits and rollout steps.

### Application Configuration {#app-config}

Configure each application according to its programming language:

- [Java](profile-java.md)
- [Go](profile-go.md)
- [Python](profile-python.md)
- [Ruby](profile-ruby.md)
- [C/C++](profile-cpp.md)
- [NodeJS](profile-nodejs.md)
- [.NET](profile-dotnet.md)
