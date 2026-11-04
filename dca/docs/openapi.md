# DCA OpenAPI：鉴权与批量采集器配置

OpenAPI 使用部署侧独立凭证，由 `DCA_OPENAPI_TOKEN` 配置，DCA 容器本地验证。其他客户的观测云 API Key、其他 DCA 的凭证、页面 Cookie 均不能替代此凭证。接口凭证具有本实例的管理权限，不继承观测云成员角色；页面仍使用原有观测云 SSO、空间切换与 `dca.*` 权限。

## 页面批量配置

入口为「主机管理 → 勾选主机 → 批量操作 → 编辑采集器配置」。列表右上角的「配置任务」可重新打开历史任务，不需要重新勾选主机。

页面沿用现有 DCA 主题、Ant Design 弹窗和配置编辑器。通过观测云 SSO Cookie 验证当前账户的 `dca.*` 权限，不在页面填写或保存 API Key。仅配置持久化 `DCA_DB_PATH` 即可启用页面任务；外部 OpenAPI 仍须配置 `DCA_OPENAPI_TOKEN`。

页面接口 `/api/bulk-config` 复用同一持久化任务队列、五节点并发限制、文件备份和版本检查。Cookie 写操作要求同源 `Origin`，任务记录由观测云验证的账户 UUID，不保存登录 Token。任务列表和详情不返回配置正文。

修改、删除从参考主机的实际采集器和文件清单中选择，选定文件后自动读取正文；不猜测 `cpu.conf` 等默认路径。可切换参考主机。新增从采集器模板起步，只需指定新文件名。参考清单不代表所有节点均存在该文件，提交前仍逐台预检。

支持新增、整文件修改和删除、逐台预检与差异检查、明确移除不可执行节点、仅保存/重载/重启、结果查询及暂停/继续。未成功写入的失败节点可重新读取配置并创建新任务；成功写入或结果未确认的节点不会自动重复下发。

页面预检会复用相同的配置正文，保留的不同正文合计最多 16 MiB。超限时会明确阻止提交对应目标，可减少主机数量，或移除超限目标后分批执行。此限制只针对页面预检保留的正文，不改变 OpenAPI 的任务目标数量上限。

SNMP Profile 入口为「批量操作 → 编辑 SNMP Profile」，也可在编辑弹窗切换配置类型。仅管理 `conf.d/snmp/extra_profiles/*.yaml` 自定义文件；内置 Profile 只读。逐台预检 YAML、继承依赖和删除依赖，执行时重新校验并检查文件版本。修改和删除前备份到 DK 的 `data/dca/snmp-profile-backups/`，备份权限为 `0600`。旧 DK 未上报 `snmp_profile_batch_supported` 时拒绝批量写入，不降级执行。

批量弹窗的新增和修改均可搜索、选择参考主机上的内置 YAML 模板。新增默认将模板同名文件写入 `extra_profiles`，作为自定义覆盖，内置原文件保持不变；修改时仍以选定的自定义文件为目标。每个模板的编辑草稿独立保留，提交前逐台校验实际主机上的继承依赖。

所有任务共用 5 个并发名额，同一节点串行；不同节点可交错处理。同一文件的两次修改如果都基于旧版本，前一个完成后，后一个会因版本变化被拒绝，不会自动覆盖或合并。重载在现有 DK 进程内重新加载采集器，重启则重新启动整个进程，两种方式均会短暂中断采集。

## 启用

```shell
docker run -d --name dca -p 8000:80 \
  -v dca-data:/var/lib/dca \
  -e DCA_DB_PATH=/var/lib/dca/dca.sqlite \
  -e DCA_OPENAPI_TOKEN="$DCA_OPENAPI_TOKEN" \
  <包含本次改动的 DCA 镜像>
```

- `DCA_OPENAPI_TOKEN`：本 DCA 实例的独立接口凭证，32～512 个非空白字符，建议使用 `openssl rand -hex 32` 生成，每个部署使用不同值。未配置则不启用 OpenAPI。凭证通过环境变量或容器 Secret 注入，服务仅保留校验摘要，不写入任务数据库，也不转发给 DK。更换凭证后重启 DCA，旧凭证失效。任务按下文「任务状态与恢复」处理，核实节点状态后再恢复待执行目标。
- 旧的 `DCA_OPENAPI_URL` / `DF-API-KEY` 鉴权方式已替换。遗留 `DCA_OPENAPI_URL` 会拒绝启动，需移除该变量并配置实例凭证。
- 此凭证授权管理本实例接入的全部工作空间；可先通过 `GET /openapi/v1/workspaces` 获取本实例已接入的空间 UUID 和 DK 数量。只有一个空间时可省略 `X-Workspace-Uuid`，自动选择该空间；多个空间时必须通过此头明确选择，目标 DK 和任务按选中空间查询，不能混入其他空间目标。空间头是实例管理员的路由选择，不是观测云账号或权限声明。
- `DCA_DB_PATH`：实际文件路径，不能用默认的 `:memory:` 或 SQLite URI。目录须存在，并挂持久卷。启用时数据库文件权限设为 `0600`。
- 对外提供 HTTPS（DCA TLS 或可信反向代理）；`DCA_CONSOLE_PROXY` 继续用于页面登录所需的观测云 Console 请求。
- 当前任务执行器支持单 DCA 实例；不要让多个实例共享同一个任务数据库。
- 配置增删改使用新增的 DK 协议，需同时更新 DK 和主机上的 upgrader。旧节点会返回不支持或不可用，不降级成缺少版本检查的旧配置写入。

数据库保存固定配置内容、目标、操作者标识、幂等键及逐节点结果，配置内容可能包含密码，需保护数据库、持久卷和备份。任务查询响应不回传配置内容。实例凭证不进入数据库或任务。共享同一凭证的接口调用统一记为 `deployment`，无法区分具体成员；页面任务继续记录实际登录账号。

## 接口鉴权

```http
GET /openapi/v1/hosts
Authorization: Bearer <本 DCA 的 DCA_OPENAPI_TOKEN>
X-Workspace-Uuid: <目标工作空间 UUID，单空间可省略>
```

缺少凭证、错误凭证或其他部署的凭证均返回 HTTP 401；显式传入非法空间选择，或多个空间时未选择，返回 HTTP 400。只传观测云 `DF-API-KEY`、Cookie、查询参数或请求体中的凭证均不通过。外部请求不调用观测云 API Key 验证接口，私有部署也不依赖该接口。网页 Cookie 路由不接受此 Bearer 凭证代替原有登录。

客户端使用 HTTPS 访问 DCA，不将凭证放到 URL。不要给每个客户使用相同凭证。任务执行结果和日志不返回或保存该凭证。

先用同一个凭证获取空间列表，无需预先知道 UUID：

```shell
curl -H "Authorization: Bearer $DCA_OPENAPI_TOKEN" \
  https://<DCA地址>/openapi/v1/workspaces
```

返回 `content: [{"workspace_uuid":"wksp_xxx","host_count":3}]`。它列出本 DCA 节点清单中的空间，不查询观测云账号名下的全部空间。接口支持与主机列表相同的 `limit/offset` 分页。空清单返回 `[]`，无默认空间时仍可通过显式空间头查询历史任务。

## 已实现接口

所有路径相对 `/openapi/v1`，使用真实 HTTP 状态码；JSON 返回 `success/code/content/errorCode/message`。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/workspaces` | 列出本 DCA 已接入的工作空间 UUID 与 DK 数量；只需实例凭证，不需要空间头；支持 `limit/offset` |
| GET | `/hosts` | 工作空间内的节点列表；`limit` 为 1～200，默认 100，`offset` 默认 0；支持现有 `search`、`filter` 语法 |
| GET | `/hosts/{host_id}/collector-config?input=cpu&file_name=cpu.conf` | 读取指定采集器配置，返回 `content` 和 SHA-256 `revision` |
| GET | `/hosts/{host_id}/snmp-profiles` | `files` 为可管理的自定义文件名，`templates` 为只读内置模板名；不返回主机目录 |
| GET | `/hosts/{host_id}/snmp-profile?file_name=vendor.yaml` | 读取自定义 YAML Profile 和 SHA-256 `revision`；`category=builtin` 可读取内置模板，仅限读取 |
| POST | `/hosts/{host_id}/snmp-profile/validate` | 逐台校验候选 YAML 或删除依赖；请求为 `operation/file_name/content`，删除不传正文；不修改文件 |
| POST | `/tasks` | 批量新增、修改、删除配置，或者独立重载、重启 |
| GET | `/tasks/{task_id}` | 总体状态及各节点状态数量 |
| GET | `/tasks/{task_id}/targets` | 分页查询逐节点结果，`limit/offset` 同上 |
| POST | `/tasks/{task_id}/pause` | 暂停后续目标派发，已运行的目标继续执行 |
| POST | `/tasks/{task_id}/resume` | 继续派发尚未执行的目标 |

`host_id` 使用节点列表返回的连接身份，不使用临时数据库行号。网络地址、主机名或 DCA 地址改变可能使身份改变；此时重新查询和选择目标。不能用主机名猜测替代节点。

## 批量新增

以下为示例 JSON。用真实 `host_id` 替换占位符；一次任务支持 1～5000 个显式目标，重复或跨空间目标会使整个请求失败，不会部分接收。

```json
{
  "operation": "create",
  "input": "cpu",
  "file_name": "automation.conf",
  "content": "[[inputs.cpu]]\n  percpu = true\n",
  "apply": "save",
  "targets": [
    {"host_id": "<host-1>"},
    {"host_id": "<host-2>"}
  ]
}
```

提交 `/tasks` 必须提供 `Idempotency-Key`，长度 1～128 字符。同一工作空间和部署凭证身份下，同一键、相同请求返回原任务；内容不同返回 `409`。首次提交返回 `202` 和任务 ID。任务先落盘，再由后台执行；HTTP 请求结束或浏览器关闭不影响任务。

`input` 和 `file_name` 只接受不带目录的名称。DK 写入自己的 `conf.d/<input>/<file_name>`，适配不同安装目录和操作系统。仅允许同一采集器的 TOML 内容，不允许通过此接口修改主配置、Pipeline 或任意主机文件。

## 批量 SNMP Profile

同一个 `/tasks` 接口支持 `resource: "snmp_profile"`，使用同一持久化队列、并发限制、暂停/继续和结果查询。未传 `resource` 的旧请求仍按采集器 TOML 配置处理。任务元数据包含 `resource`，不回传 YAML 正文。

```json
{
  "resource": "snmp_profile",
  "operation": "create",
  "input": "snmp",
  "file_name": "vendor-router.yaml",
  "content": "extends: [generic-router.yaml]\nsysobjectid: '1.3.6.1.4.1.12345.*'\ndevice: {vendor: custom}\n",
  "apply": "save",
  "targets": [{"host_id": "<host-1>"}, {"host_id": "<host-2>"}]
}
```

用实际设备的 sysObjectID 替换示例值。`operation` 可为 `create/update/delete`；修改和删除必须为每个目标传入其当前 `revision`，删除不传 `content`。每台 DK 独立校验本机的继承关系，缺少依赖或模板仍被引用时仅该目标失败，其他目标继续处理。`apply` 支持 `save/reload/restart`，生效会影响该主机上使用对应 Profile 的 SNMP 设备。继承依赖文件需要先以单独批次下发，不支持在一条任务中隐式创建多个文件。

## 批量修改与删除

先通过配置读取接口取得每台节点的 `revision`，再提交任务：

```json
{
  "operation": "update",
  "input": "cpu",
  "file_name": "automation.conf",
  "content": "[[inputs.cpu]]\n  percpu = false\n",
  "apply": "reload",
  "targets": [
    {"host_id": "<host-1>", "revision": "<该节点当前的 64 位 SHA-256>"},
    {"host_id": "<host-2>", "revision": "<该节点当前的 64 位 SHA-256>"}
  ]
}
```

删除时将 `operation` 改为 `delete`，移除 `content`，同样需要每个目标的当前 `revision`。新增遇到同名文件报冲突；修改不会重建已删除的文件；修改和删除发现版本变化会失败。检查与变更在 DK 内串行执行，也与已有 DCA 配置保存、删除共用锁；本机直接编辑文件不受该锁管理。

配置上限 1 MiB，校验 TOML 格式和采集器范围；采集器具体参数是否可加载仍由重载结果判断。修改和删除之前把原内容备份到 DK 的 `data/dca/config-backups/*.bak`（`0600`），该目录不会被作为采集配置加载。当前不自动回滚，也不自动清理备份，运维需按保留策略管理。

## 生效与独立批量操作

- `apply: save`（默认）：只保存或删除文件，不触发生效操作。
- `apply: reload`：文件变更成功后调用 DK 重载；单独记录重载结果。
- `apply: restart`：文件变更成功后请求服务重启，并检查节点重新在线、状态正常且启动时间改变。
- 独立重载或重启：仅传 `operation: reload/restart` 和 `targets`，不带配置内容或 `apply`。

全局最多并发 5 个目标，同一工作空间、同一节点在任务执行器内串行。最大 100 个未完成任务。离线、繁忙或容器节点的变更任务会逐节点失败并记录原因，不会影响其他节点。

## 任务状态与恢复

- 任务 `state`：`active`、`paused`、`completed`。`completed` 表示所有目标已结束，是否成功以逐节点状态和计数为准。
- 目标 `state`：`queued`、`running`、`succeeded`、`failed`、`unconfirmed`。
- `config_status`、`apply_status` 分别表示文件操作与生效操作，可为 `pending/running/succeeded/failed/unconfirmed/not_requested`。
- 超时、连接丢失或进程中断可能发生在命令已执行之后，因此记为 `unconfirmed`，不自动重试。
- DCA 重启后，将原先运行中的目标标为待确认，未执行目标暂停；待 DK 重新连接、核对结果后调用 `resume`。已完成的目标不会重新执行。
- 临时存储写入失败时，执行器保留节点占位并重试状态落库，不会重新下发已执行的 DK 操作。若等待期间超过执行时限，尚未下发的操作会跳过；进程重启仍按待确认、暂停策略恢复。
- 重试失败项时，先读取真实配置、确认进程状态，再用新幂等键创建仅包含需要重试节点的新任务。没有把不明结果一键重试的接口。
- 更换实例凭证并重启 DCA 后，旧凭证不能发起新请求；已运行但未确认结果的目标记为 `unconfirmed`，待执行目标暂停；管理员核实节点状态后，用新凭证调用 `resume` 恢复任务。

HTTP `401` 表示凭据无效，`400` 表示参数或空间选择不合法，`404` 表示资源不存在，`409` 表示幂等冲突，`503` 表示任务队列不可用。逐节点配置冲突记录在任务结果中。

## 验证

```shell
go test ./dca/server ./dca/websocket ./cmd/dca
go test ./internal/httpapi ./cmd/upgrader/upgrader -run 'TestCollectorConfig|Test.*DCA|Test.*DatakitConfig|Test.*Action'
go test -tags integration ./dca/server -run TestOpenAPIRealAgentConfigLifecycle -count=1
```

集成测试使用独立部署凭证、真实 HTTP/WebSocket 和实际 DK 文件处理函数，检查新增、读取版本、修改、删除的完整流程。三节点测试环境已验证真实 Console SSO 登录及独立凭证的批量配置操作；Dataway 与服务管理仍为隔离测试组件，此验证不代表大规模压测或真实 SNMP 设备轮询。

命令行调用示例见 `dca/e2e/openapi/manage.py`，它从进程环境读取 `DCA_OPENAPI_TOKEN`，不输出凭证。`--list-workspaces` 列出空间；单空间自动选择，多空间使用 `--workspace` 或 `DCA_WORKSPACE_UUID`。
