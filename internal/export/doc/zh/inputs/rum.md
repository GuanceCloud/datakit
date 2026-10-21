---
title     : 'RUM'
summary   : '采集用户行为数据'
tagsGroup: '应用与中间件'
tags:
  - 'Web'
  - '用户体验'
__int_icon      : 'icon/rum'
dashboard :
  - desc  : '暂无'
    path  : '-'
monitor   :
  - desc  : '暂无'
    path  : '-'
---


{{.AvailableArchs}}

---

RUM（Real User Monitor）采集器用于收集网页端或移动端上报的用户访问监测数据。

## 配置 {#config}

### 接入方式 {#supported-platforms}

<div class="grid cards" markdown>
- :material-web: [JavaScript](../real-user-monitoring/web/app-access.md)
- :material-wechat: [微信小程序](../real-user-monitoring/miniapp/app-access.md)
- :material-android: [Android](../real-user-monitoring/android/app-access.md)
- :material-apple-ios: [iOS](../real-user-monitoring/ios/app-access.md)
- [Flutter](../real-user-monitoring/flutter/app-access.md)
- :material-react:[ReactNative](../real-user-monitoring/react-native/app-access.md)
</div>

### 前置条件 {#requirements}

- 将 DataKit 部署成公网可访问

建议将 RUM 以单独的方式部署在公网上，不要跟已有的服务部署在一起（如 Kubernetes 集群）。因为 RUM 这个接口上的流量可能很大，集群内部的流量会被它干扰到，而且一些可能的集群内部资源调度机制，可能影响 RUM 服务的运行。

- 在 DataKit 上[安装 IP 地理信息库](../datakit/datakit-tools-how-to.md#install-ipdb)
- 自 [1.2.7](../datakit/changelog.md#cl-1.2.7) 之后，由于调整了 IP 地理信息库的安装方式，默认安装不再自带 IP 信息库，需手动安装

### 采集器配置 {#input-config}

<!-- markdownlint-disable MD046 -->
=== "主机安装"

    进入 DataKit 安装目录下的 `conf.d/samples` 目录，复制 `{{.InputName}}.conf.sample` 并命名为 `{{.InputName}}.conf`。示例如下：
    
    ```toml
    {{ CodeBlock .InputSample 4 }}
    ```

    或者直接在 *datakit.conf* 中默认采集器中开启即可：

    ``` toml
    default_enabled_inputs = [ "rum", "cpu", "disk", "diskio", "mem", "swap", "system", "hostobject", "net", "host_processes" ]
    ```

    配置好后，[重启 DataKit](../datakit/datakit-service-how-to.md#manage-service) 即可。

=== "Kubernetes"

    在 *datakit.yaml* 中，环境变量 `ENV_DEFAULT_ENABLED_INPUTS` 增加 `rum` 采集器名称（如下 `value` 中第一个所示）：

    ```yaml
    - name: ENV_DEFAULT_ENABLED_INPUTS
      value: rum,cpu,disk,diskio,mem,swap,system,hostobject,net,host_processes,container
    ```
<!-- markdownlint-enable MD046 -->

### 安全限制 {#security-setting}

参见 [DataKit API 访问控制](../datakit/datakit-conf.md#public-apis)。

### 禁用 DataKit 404 页面 {#disable-404}

可通过如下配置，禁用公网访问 DataKit 404 页面：

```toml
# datakit.conf
disable_404page = true
```

## 指标 {#metric}

RUM 采集器默认会采集如下几个指标集：

- `error`
- `view`
- `resource`
- `long_task`
- `action`

## Sourcemap 转换 {#sourcemap}

通常生产环境的 js 文件或移动端 App 代码会经过混淆和压缩以减小应用的尺寸，发生错误时的调用堆栈与开发时的源代码差异较大，不便于排错。如果需要定位错误至源码中，就得借助于 sourcemap 文件。

DataKit 支持这种源代码文件信息的映射，方法是将对应符号表文件进行 zip 压缩打包，命名格式为 *[app_id]-[env]-[version].zip*，上传至 *[DataKit 安装目录]/data/rum/[platform]*，这样就可以对上报的 `error` 指标集数据自动进行转换，并追加 `error_stack_source` 字段至该指标集中。


<!-- markdownlint-disable MD046 -->
???+ warning "Sourcemap 文件限制"

    所有 Sourcemap 文件必须以 (*.map*) 作为扩展名，且单个 *.map* 文件（解压后）不超过 4GiB。
<!-- markdownlint-enable MD046 -->

### 安装 sourcemap 工具集 {#install-tools}

首先需要安装相应的符号还原工具，DataKit 提供了一键安装命令来简化工具的安装：

```shell
sudo datakit install --symbol-tools
```

如果安装过程中出现某个软件安装失败的情况，你可能需要根据错误提示手动安装对应的软件

### Zip 包打包说明 {#zip}

<!-- markdownlint-disable MD046 -->
=== "Web"

    将 js 文件经 webpack 混淆和压缩后生成的 *.map* 文件进行 zip 压缩打包，再拷贝到 *<DataKit 安装目录\>/data/rum/web* 目录下，必须要保证该压缩包解压后的文件路径与 `error_stack` 中 URL 的路径一致。 假设如下 `error_stack`：

    ```
    ReferenceError
      at a.hideDetail @ http://localhost:8080/static/js/app.7fb548e3d065d1f48f74.js:1:1037
      at a.showDetail @ http://localhost:8080/static/js/app.7fb548e3d065d1f48f74.js:1:986
      at <anonymous> @ http://localhost:8080/static/js/app.7fb548e3d065d1f48f74.js:1:1174
    ```

    需要转换的路径是 */static/js/app.7fb548e3d065d1f48f74.js*，与其对应的 sourcemap 路径为 */static/js/app.7fb548e3d065d1f48f74.js.map*，那么对应压缩包解压后的目录结构如下：

    ```
    static/
    └── js
    └── app.7fb548e3d065d1f48f74.js.map
    
    ```

    转换后的 `error_stack_source`：
    
    ```
    
    ReferenceError
      at a.hideDetail @ webpack:///src/components/header/header.vue:94:0
      at a.showDetail @ webpack:///src/components/header/header.vue:91:0
      at <anonymous> @ webpack:///src/components/header/header.vue:101:0
    ```

=== "小程序"

    同 Web 的打包方式基本保持一致，但需注意要将打包好的 `.zip` 文件拷贝到 *<DataKit 安装目录\>/data/rum/miniapp* 目录下而不是 *<DataKit 安装目录\>/data/rum/web*。

=== "Android"

    Android 目前存在两种 `sourcemap` 文件，一种是 Java 字节码经 `R8`/`Proguard` 压缩混淆后产生的 mapping 文件，另一种为 C/C++ 原生代码编译时未清除符号表和调试信息的（unstripped） `.so` 文件，如果你的安卓应用同时包含这两种 `sourcemap` 文件， 打包时需要把这两种文件都打包进 zip 包中，之后再把 zip 包拷贝到 *<DataKit 安装目录\>/data/rum/android* 目录下，zip 包解压后的目录结构类似：
    
    ```
    <app_id>-<env>-<version>/
    ├── mapping.txt
    ├── armeabi-v7a/
    │   ├── libgameengine.so
    │   ├── libothercode.so
    │   └── libvideocodec.so
    ├── arm64-v8a/
    │   ├── libgameengine.so
    │   ├── libothercode.so
    │   └── libvideocodec.so
    ├── x86/
    │   ├── libgameengine.so
    │   ├── libothercode.so
    │   └── libvideocodec.so
    └── x86_64/
        ├── libgameengine.so
        ├── libothercode.so
        └── libvideocodec.so
    ```

    默认情况下，mapping 文件将位于： *<项目文件夹\>/<Module\>/build/outputs/mapping/<build-type\>/*，`.so` 文件在用 CMake 编译项目时位于： *<项目文件夹\>/<Module\>/build/intermediates/cmake/debug/obj/*，用 NDK 编译时位于：*<项目文件夹\>/<Module\>/build/intermediates/ndk/debug/obj/*（debug 编译）或 *<项目文件夹\>/<Module\>/build/intermediates/ndk/release/obj/*（release 编译）。

    转换的效果如下：

    === "Java/Kotlin"

        转换前 `error_stack` :

        ```
        java.lang.ArithmeticException: divide by zero
            at prof.wang.activity.TeamInvitationActivity.o0(Unknown Source:1)
            at prof.wang.activity.TeamInvitationActivity.k0(Unknown Source:0)
            at j9.f7.run(Unknown Source:0)
            at java.lang.Thread.run(Thread.java:1012)
        ```
        
        转换后 `error_stack_source` :
    
        ```
        java.lang.ArithmeticException: divide by zero
        at prof.wang.activity.TeamInvitationActivity.onClick$lambda-0(TeamInvitationActivity.java:1)
        at java.lang.Thread.run(Thread.java:1012)
        ```

    === "C/C++ 原生代码"

        转换前 `error_stack` :
    
        ```
        backtrace:
        #00 pc 00000000000057fc  /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_4+12)
        #01 pc 00000000000058a4  /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_3+8)
        #02 pc 00000000000058b4  /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_2+12)
        #03 pc 00000000000058c4  /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_1+12)
        #04 pc 0000000000005938  /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_crash+112)
        ...
        ```
        
        转换后 `error_stack_source` :
    
        ```
        backtrace:
        
        Abort message: 'abort message for ftNative internal testing'
        #00 0x00000000000057fc /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_4+12)
        xc_test_call_4
        /Users/Brandon/Documents/workplace/working/StudioPlace/xCrash/xcrash_lib/src/main/cpp/xcrash/xc_test.c:65:9
        #01 0x00000000000058a4 /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_3+8)
        xc_test_call_3
        /Users/Brandon/Documents/workplace/working/StudioPlace/xCrash/xcrash_lib/src/main/cpp/xcrash/xc_test.c:73:13
        #02 0x00000000000058b4 /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_2+12)
        xc_test_call_2
        /Users/Brandon/Documents/workplace/working/StudioPlace/xCrash/xcrash_lib/src/main/cpp/xcrash/xc_test.c:79:13
        #03 0x00000000000058c4 /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_call_1+12)
        xc_test_call_1
        /Users/Brandon/Documents/workplace/working/StudioPlace/xCrash/xcrash_lib/src/main/cpp/xcrash/xc_test.c:85:13
        #04 0x0000000000005938 /data/app/~~Taci3mQyw7W7iWT7Jxo-ag==/com.ft-Q8m2flQFG1MbGImPiuAZmQ==/lib/arm64/libft_native_exp_lib.so (xc_test_crash+112)
        xc_test_crash
        /Users/Brandon/Documents/workplace/working/StudioPlace/xCrash/xcrash_lib/src/main/cpp/xcrash/xc_test.c:126:9
        ...
        ```

=== "iOS"

    iOS 平台上的 `sourcemap` 文件是以 `.dSYM` 为后缀的带有调试信息的符号表文件，一般情况下，项目编译完和 `.app` 文件在同一个目录下，如下所示：

    ``` shell
    $ ls -l Build/Products/Debug-iphonesimulator/
    total 0
    drwxr-xr-x   6 zy  staff  192  8  9 15:27 Fishing.app
    drwxr-xr-x   3 zy  staff   96  8  9 14:02 Fishing.app.dSYM
    drwxr-xr-x  15 zy  staff  480  8  9 15:27 Fishing.doccarchive
    drwxr-xr-x   6 zy  staff  192  8  9 13:55 Fishing.swiftmodule
    ```

    需要注意，XCode Release 编译默认会生成 `.dSYM` 文件，而 Debug 编译默认不会生成，需要对 XCode 做如下相应的设置：

    ```not-set
    Build Settings -> Code Generation -> Generate Debug Symbols -> Yes
    Build Settings -> Build Option -> Debug Information Format -> DWARF with dSYM File
    ```

    进行 zip 打包时，把相应的 `.dSYM` 文件打包进 zip 包即可，如果你的项目涉及多个 `.dSYM` 文件，需要一起打包到 zip 包内，之后再把 zip 包拷贝到 *<DataKit 安装目录\>/data/rum/ios* 目录下，zip 包解压后的目录结构类似如下（`.dSYM` 文件本质上是一个目录，和 macOS 下的可执行程序 *.app* 文件类似）：


    ```
    <app_id>-<env>-<version>/
    ├── AFNetworking.framework.dSYM
    │   └── Contents
    │       ├── Info.plist
    │       └── Resources
    │           └── DWARF
    │               └── AFNetworking
    └── App.app.dSYM
        └── Contents
            ├── Info.plist
            └── Resources
                └── DWARF
                    └── App
    
    ```
<!-- markdownlint-enable MD046 -->

---

<!-- markdownlint-disable MD046 -->
???+ info "RUM Headless 说明"

    对于 [RUM Headless](../dataflux-func/headless.md) 用户，可以直接在页面上上传压缩包即可，无需执行下面的文件上传和删除操作。
<!-- markdownlint-enable MD046 -->

### 文件上传和删除 {#upload-delete}

打包完成后，除了手动拷贝至 DataKit 相关目录，还可通过 http 接口上传和删除该文件。

> 从 DataKit [:octicons-tag-24: Version-1.16.0](../datakit/changelog.md#cl-1.16.0) 起，原先通过 DCA 服务来提供的 sourcemap 相关接口已经弃用，转至 DataKit 服务中。

[上传](../datakit/apis.md#api-sourcemap-upload)：

```shell
curl -X PUT '<datakit_address>/v1/sourcemap?app_id=<app_id>&env=<env>&version=<version>&platform=<platform>&token=<token>' -F "file=@<sourcemap_path>" -H "Content-Type: multipart/form-data"
```

[删除](../datakit/apis.md#api-sourcemap-delete)：

```shell
curl -X DELETE '<datakit_address>/v1/sourcemap?app_id=<app_id>&env=<env>&version=<version>&platform=<platform>&token=<token>'
```

[验证 sourcemap](../datakit/apis.md#api-sourcemap-check):

```shell
curl -X GET '<datakit_address>/v1/sourcemap/check?app_id=<app_id>&env=<env>&version=<version>&platform=<platform>&error_stack=<error_stack>'
```

变量说明：

- `<datakit_address>`: DataKit 服务的地址，如 `http://localhost:9529`
- `<token>`: 配置文件 `datakit.conf` 中 `dataway` 的 token
- `<app_id>`: 对应 RUM 的 `applicationId`
- `<env>`: 对应 RUM 的 `env`
- `<version>`: 对应 RUM 的 `version`
- `<platform>` 应用平台，当前支持 `web/miniapp/android/ios`
- `<sourcemap_path>`: 待上传的 `sourcemap` 压缩包文件路径
- `<error_stack>`: 需要验证的 `error_stack`

<!-- markdownlint-disable MD046 -->
???+ note
    - 上传和删除接口需要进行 `token` 认证
    - 该转换过程，只针对 `error` 指标集
    - 当前只支持 Javascript/Android/iOS 的 sourcemap 转换
    - 如果未找到对应的 sourcemap 文件，将不进行转换
    - 通过接口上传的 sourcemap 压缩包，不需要重启 DataKit 即可生效。但如果是手动上传，需要重启 DataKit，方可生效
<!-- markdownlint-enable MD046 -->

## CDN 标注 {#cdn-resolve}

对于 `resource` 指标，DataKit 尝试分析资源是否使用了 CDN 以及对应的 CDN 厂家，当指标集中的 `provider_type` 字段值是 "CDN" 时，表明该资源使用了 CDN，此时 `provider_name` 字段值为具体的 CDN 厂家名称。

### 自定义 CDN 查询列表 {#customize-cdn-map}

DataKit 内置了一个主流 CDN 厂家信息列表，如果发现你所使用的 CDN 无法被正常识别，可以在配置文件中修改该列表，配置文件默认位于 */usr/local/datakit/conf.d/rum/rum.conf*，具体根据你的 DataKit 安装位置确定，其中的 `cdn_map` 配置项即用于自定义 CDN 列表集，配置值是一个类似如下的 JSON：

```json
[
  {
    "domain": "alicdn.com",
    "name": "阿里云 CDN",
    "website": "https://www.aliyun.com"
  },
  ...
]
```

可以简单复制 [内置 CDN 配置列表](built-in_cdn_dict_config.md){:target="_blank"} 并修改后直接粘贴到配置文件中，修改完需要重启 DataKit。

## RUM 会话重放 {#rum-session-replay}

从 DataKit [:octicons-tag-24: Version-1.5.5](../datakit/changelog.md#cl-1.5.5) 版本开始支持采集 RUM 会话重放数据，该功能需要修改 RUM 采集器配置，增加配置项 `session_replay_endpoints` 并重启 DataKit。

```toml
[[inputs.rum]]
  ## profile Agent endpoints register by version respectively.
  ## Endpoints can be skipped listen by remove them from the list.
  ## Default value set as below. DO NOT MODIFY THESE ENDPOINTS if not necessary.
  endpoints = ["/v1/write/rum"]

  ## use to upload rum screenshot,html,etc...
  session_replay_endpoints = ["/v1/write/rum/replay"]

  ...
```

<!-- markdownlint-disable MD046 -->
???+ info

    RUM 配置文件默认位于 */usr/local/datakit/conf.d/rum/rum.conf*（Linux/macOS）和 *C:\\Program Files\\datakit\\conf.d\\rum*（Windows），具体根据你所使用的操作系统和 DataKit 安装位置确定。
<!-- markdownlint-enable MD046 -->

### RUM 会话重放图片资源接口 {#rum-session-replay-assets}

当前版本的 RUM 采集器额外提供了 3 个用于 Session Replay 图片资源的接口：

- `POST /v1/write/rum/replay_assets`
- `POST /v1/check/rum/replay_assets`
- `GET /v1/inner/rum/replay_assets`

这些接口由 DataKit 的 RUM 采集器直接提供，客户端请求时不需要再额外携带 `token` 和 `to_headless` 参数。

#### 上传图片资源 {#rum-session-replay-assets-upload}

使用 `multipart/form-data` 请求 `POST /v1/write/rum/replay_assets`，其中：

- `appid`：RUM 应用 ID
- `tags`：可选的 RUM 关联标签 JSON 对象。SDK 开启 `enableLinkRumKeys` 后，应在此字段中传入关联标签，例如 `{"wgtid":"<linkedrumtagvalue>"}`
- `files`：重复字段，可同时上传多个文件

示例：

```shell
curl -X POST 'http://localhost:9529/v1/write/rum/replay_assets' \
  -F 'appid=web_abcdefg123456789' \
  -F 'tags={"wgtid":"linked-rum-tag"}' \
  -F 'files=@1.png' \
  -F 'files=@2.png'
```

`app_id` 仍可作为旧 SDK 的兼容字段，但新接入应使用 `appid`。

返回示例：

```json
{
  "content": {
    "success": ["1.png", "2.png"],
    "failures": []
  }
}
```

<!-- markdownlint-disable MD046 -->
???+ note

    - `upload` 接口返回的是 DataKit 当前请求中“是否成功接收并写入本地上传队列”
    - 它不表示文件已经被后台 worker 成功转发到 DataWay
    - 如果需要确认文件当前是否已经可被 Session Replay 侧读取，应调用后文的 `check` 接口
    - DataKit 会保留原始 multipart 请求，并解析 `tags` 中的关联标签；可参与分流的标签键由 DataWay 的 Sinker 配置决定
<!-- markdownlint-enable -->

#### 检查图片资源是否已可用 {#rum-session-replay-assets-check}

使用 `application/json` 请求 `POST /v1/check/rum/replay_assets`。

请求体示例：

```json
{
  "appid": "web_abcdefg123456789",
  "files": ["1.png", "abc.txt"],
  "tags": {
    "wgtid": "linked-rum-tag"
  }
}
```

示例：

```shell
curl -X POST 'http://localhost:9529/v1/check/rum/replay_assets' \
  -H 'Content-Type: application/json' \
  -d '{"appid":"web_abcdefg123456789","files":["1.png","abc.txt"],"tags":{"wgtid":"linked-rum-tag"}}'
```

返回示例：

```json
{
  "content": {
    "1.png": true,
    "abc.txt": false
  }
}
```

返回值中：

- `true` 表示该文件当前已经可被 DataWay 读取
- `false` 表示该文件当前仍不可用，可能尚未上传完成，也可能文件本身不存在

当 SDK 开启 `enableLinkRumKeys` 时，upload 和 check 都应使用同一组 `tags`。DataKit 会将这些标签交给 DataWay 的 Sinker 路由逻辑；DataWay 使用 v1 或 v2 Sinker Header 由其自身配置决定。

#### 获取图片资源内容 {#rum-session-replay-assets-get}

使用 `GET /v1/inner/rum/replay_assets` 按文件名读取单个图片资源，请求参数：

- `workspace_uuid`：工作空间 UUID
- `app_id`：RUM 应用 ID
- `file`：文件名

示例：

```shell
curl -X GET 'http://localhost:9529/v1/inner/rum/replay_assets?workspace_uuid=wksp_xxx&app_id=web_abcdefg123456789&file=1.png' \
  --output 1.png
```

该接口成功时直接返回文件二进制内容；失败时返回对应的 HTTP 状态码和错误响应。

### RUM 会话重放数据的过滤 {#rum-session-replay-filter}

从 DataKit [:octicons-tag-24: Version-1.20.0](../datakit/changelog.md#cl-1.20.0) 版本开始支持利用配置过滤掉不需要的会话重放数据，新增的配置项名称为 `filter_rules`， 格式类似如下（可以参考 `rum.conf.sample` RUM 示例配置文件）：

```toml
[inputs.rum.session_replay]
#   cache_path = "/usr/local/datakit/cache/session_replay"
#   cache_capacity_mb = 20480
#   clear_cache_on_start = false
#   upload_workers = 16
#   send_timeout = "75s"
#   send_retry_count = 3
   filter_rules = [
       "{ service = 'xxx' or version IN [ 'v1', 'v2'] }",
       "{ app_id = 'yyy' and env = 'production' }"
   ]
```

`filter_rules` 是一个规则数组，每一条规则之间是"或"的逻辑关系，也就是说某条会话重放数据只要命中其中任何一条规则就会被丢弃，只有全部规则都没命中才会被保留。过滤规则目前支持的字段如下表所示：

| 字段名                 | 类型     | 说明                 | 示例              |
|---------------------|--------|--------------------|-----------------|
| `app_id`            | string | 应用 ID              | appid_123456789 |
| `service`           | string | 服务名称               | user_center     |
| `version`           | string | 服务版本               | v1.0.0          |
| `env`               | string | 服务部署环境             | production      |
| `sdk_name`          | string | RUM SDK 名称         | df_web_rum_sdk  |
| `sdk_version`       | string | RUM SDK 版本         | 3.1.5           |
| `source`            | string | 数据来源               | browser         |
| `has_full_snapshot` | string | 是否是全量数据            | false           |
| `raw_segment_size`  | int    | 原始会话重放数据的大小（单位：字节） | 656             |
