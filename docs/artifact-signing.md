# 安装与升级制品签名

对应 GitLab Issue #3366。本次范围为 DataKit 安装包（含 Lite/ELinker）及其安装升级链：installer、Upgrader、安装脚本和版本信息。共享 `data.tar.gz`、APM launcher、Java/PHP 资源不要求签名，无需补签现有资源。发布采用标准 RSA PKCS#1 v1.5 / SHA-256 签名；制品摘要使用 SHA-256。Go、Unix OpenSSL 和 Windows .NET 验证同一份原始 manifest 字节。没有增加 Go 依赖。

流程只有三步：

1. 构建时将可信公钥固定进安装器、Upgrader 和安装脚本。
2. 发布时计算制品的 SHA-256，把摘要、版本和平台写入 manifest，再用私钥签名。
3. 安装时用内置公钥验签，核对版本、平台和制品摘要；全部通过后才解包或执行。

TLS 是独立的一层保护：下载客户端使用系统 CA 和域名校验，不再设置 `InsecureSkipVerify`。使用企业自签 CA 时，将 CA 安装到系统信任库。

## 密钥与构建

由发布负责人创建和保管 RSA 密钥，建议 3072 位。代码接受 2048–8192 位。私钥不得进入仓库、安装包、日志或普通 OSS 上传账号。

GitLab 只需配置下文的四个 `DK_PROD_*` / `DK_TEST_*` File 变量。以下两个名称是构建程序的内部输入，由 CI 自动赋值，不需要另建 GitLab 变量：

- `DK_RELEASE_PUBLIC_KEYS_FILE`：构建机上的 PEM `PUBLIC KEY` 文件，可串接多个可信公钥。构建时固定到 installer、Upgrader、DataKit 及安装脚本中；production/testing 构建缺失时失败。
- `DK_RELEASE_SIGNING_KEY_FILE`：发布阶段使用的 PEM PKCS8 或 PKCS1 RSA 私钥文件，由发布任务提供。
- 本地无公钥仍可编译和运行单元测试，但产物拒绝安装/升级，不能发布。没有用于生产的测试密钥或运行时跳过验证开关。

构建会在产物目录记录所用公钥集合。发布时检查集合未变、私钥对应公钥在集合中，再开始签名。所有安装制品及其别名各自生成 sidecar。不得在构建完成后只更换公钥变量而继续发布旧二进制。

密钥轮换和丢失后的恢复方式见下文「CI 丢失、私钥丢失和轮换」。

## 首次接入 GitLab CI

### 1. 生成并备份密钥

生产和测试环境分别生成一对密钥，长期复用，不要每次运行 CI 都重新生成。已有密钥时直接使用，跳过生成步骤。首次生成在受控机器上、仓库目录之外执行；以下命令在目标目录已存在时停止，避免覆盖旧密钥：

```sh
(
  set -eu
  umask 077
  signing_dir="$HOME/datakit-release-keys"
  mkdir -m 700 "$signing_dir"
  cd "$signing_dir"
  for signing_env in production testing; do
    mkdir "$signing_env"
    openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out "$signing_env/release-private.pem"
    openssl pkey -in "$signing_env/release-private.pem" -pubout -out "$signing_env/release-public.pem"
    openssl pkey -in "$signing_env/release-private.pem" -check -noout
    openssl pkey -in "$signing_env/release-private.pem" -aes-256-cbc -out "$signing_env/release-private.backup.pem"
  done
)
```

`production/` 和 `testing/` 各包含公钥、私钥及加密私钥备份。备份命令会要求输入密码并确认。CI 使用未加密的 `release-private.pem`；`release-private.backup.pem` 只用于恢复，应转存到独立受控存储，密码保存在密码管理器中。CI 不能作为唯一备份。记录公钥指纹及保管人，可用 `openssl pkey -pubin -in release-public.pem -outform DER | openssl dgst -sha256` 计算公钥指纹。

### 2. 配置四个文件变量

在项目 **Settings → CI/CD → Variables** 中添加以下四项变量，Type 均选择 **File**，Environment scope 均选择 **All (`*`)**。Value 填完整 PEM 内容而非本地文件路径，关闭 **Expand variable reference**：

| Key | Value 对应文件（相对 `$HOME/datakit-release-keys`） | Description |
| --- | --- | --- |
| `DK_PROD_PUBLIC_KEYS_FILE` | `production/release-public.pem` | Public keys embedded in installers to verify production artifacts. |
| `DK_PROD_PRIVATE_KEY_FILE` | `production/release-private.pem` | Private key used by CI to sign production artifacts before publishing. |
| `DK_TEST_PUBLIC_KEYS_FILE` | `testing/release-public.pem` | Public keys embedded in test installers to verify test artifacts. |
| `DK_TEST_PRIVATE_KEY_FILE` | `testing/release-private.pem` | Private key used by CI to sign test artifacts before publishing. |

完成独立备份后，至少为 `DK_PROD_PRIVATE_KEY_FILE` 开启 **Protect variable**，让生产私钥只进入受保护分支/标签的流水线。若四项都开启，需先确认测试发布分支也受保护，否则测试任务无法取得对应变量。公钥不需要保密，是否保护可按构建流程决定。不同变量名和 File 类型都不隔离任务权限；未保护的私钥可能被普通分支的 CI 代码读取。多行 PEM 可选择 Visible，但任务必须避免输出私钥，也不要开启调试跟踪。发布 Runner 必须受控。

GitLab 会把 File 变量内容写入临时文件，将文件路径提供给环境变量。`release-prod-guance`、`release-prod-tw` 使用 `DK_PROD_*`；`release-testing-guance`、`release-testing-tw` 使用 `DK_TEST_*`。发布任务将它们映射到构建程序读取的 `DK_RELEASE_PUBLIC_KEYS_FILE`、`DK_RELEASE_SIGNING_KEY_FILE`，这两个通用名称不需要在 GitLab 中另建变量。

缺少文件变量时，发布任务在正式构建前退出，不会使用另一套密钥兜底；公私钥匹配和构建公钥一致性在签名、上传安装制品前检查。普通单元测试/MR 构建不需要这些密钥。原来的 `resource_group: production` 继续用于任务排队，不参与密钥选择，无需为本方案创建 GitLab 环境。

上述配置让两个品牌共用各自生产/测试的密钥对，生产信任集合不得包含测试公钥。File 变量的使用方式见 [GitLab 文档](https://docs.gitlab.com/ci/variables/#use-file-type-cicd-variables)。

### 3. 验证测试发布

使用独立测试密钥验证在线安装、离线安装和升级：DataKit 安装包签名缺失或内容被篡改时拒绝继续；现有共享资源无需签名也能正常安装。验证通过后按既有流程发布生产版本。

`make testing` 和 `make production` 都会上传制品，只能在已授权发布时运行。首次取得新安装器/脚本仍需可信 HTTPS 或受控分发；旧安装器没有新增的验签能力，需要通过可信渠道升级。不要为了安装旧的未签名制品而关闭验证。

## CI 丢失、私钥丢失和轮换

- CI 或变量丢失、独立备份还在：从备份恢复原密钥对和上述四个 File 变量，核对公钥指纹，客户安装器无需更换。
- 私钥及备份全部丢失：以前的签名仍可验证，但无法用原身份签发新版本。新私钥生成的签名不会被旧客户端接受，需要通过可信渠道迁移到内置新公钥的安装器/Upgrader。
- 计划轮换：先发布同时信任旧、新公钥且由旧私钥签名的过渡版本，待客户端升级后再切换签名私钥；移除旧公钥需要后续升级。过渡期内构建和发布必须使用相同的公钥集合。
- 私钥可能泄露：按安全事件处理，停止使用受影响密钥，并由发布负责人安排可信渠道迁移，包括离线客户端。该机制不是自动密钥撤销服务，仅恢复 CI 或删除 CI 变量不会撤销旧客户端对该公钥的信任。

需要从加密备份恢复时，在对应备份目录执行以下命令，按提示输入备份密码。恢复的是原私钥，不需要更换客户端公钥：

```sh
(
  umask 077
  openssl pkey -in release-private.backup.pem -out release-private.restored.pem
)
```

## 制品格式与分发

每个制品附带 `.manifest` 和 `.manifest.sig`。manifest 为 UTF-8/ASCII，固定八行且以 LF 结束：

```text
datakit-artifact-v1
installer
2.18.0
linux
arm64
installer-linux-arm64-2.18.0
12345
<64 位小写 SHA-256 十六进制摘要>
```

字段依次为格式、用途、版本、OS、架构、发布文件名、字节数、SHA-256。签名文件是对整个 manifest 原始字节生成的二进制 RSA/SHA-256 签名。在线下载要求文件名匹配；离线重命名保留用途、版本、平台约束。

主发布 CI 自动为版本信息、安装脚本、installer、DataKit 各变体和 Upgrader 生成签名并上传，无需手动签名工具。共享资源继续使用原下载和分发流程。

发布代码先上传版本化制品和 sidecar，再上传 `install.sh`、`install.ps1`、`version` 等入口及其 sidecar；避免在正在使用的版本路径重打包。镜像同步期间缺少任一文件时客户端会失败关闭，可在同步完成后重试。

## 信任链与兼容性

- HTTPS 恢复系统 CA 验证。企业 CA 安装到系统信任库；签名制品下载器拒绝 HTTPS 降级重定向。私有 HTTP 镜像仍可承载已签名制品。
- Unix 脚本要求 OpenSSL，Windows 脚本使用 .NET；两者在执行 installer 前检查签名、版本、平台、大小和摘要。
- 首次取得的脚本/安装器必须已受信任，例如经核验的发布交付或可信管理系统分发。若攻击者能替换最初的验签程序及公钥，后续签名没有保护作用。首次 `curl | bash` 的脚本仍以 HTTPS 等获取渠道为信任起点。
- 已有可信 Upgrader 验证 `version` 和版本化安装脚本，自动升级拒绝向更低版本回退；显式指定旧版本仍允许，但必须有合法签名。CI 的 `<版本>-testing_<分支>` 在比较时视为该版本的 testing 预发布，不按分支名字母顺序判断高低；签名及下载路径仍精确匹配完整版本字符串。
- 安装器先把 DataKit 和 Upgrader 包下载到临时文件，限制读取量为签名大小加一字节（单制品上限 8 GiB），验证成功后解包。共享资源不验签；`data.tar.gz` 只允许写入 `data/` 及根目录的 `._data` 元数据，APM 资源使用各自专用目录。资源归档禁止越界路径和父目录符号链接。临时文件随后删除；不会将整个包载入内存。安装前需留有所有必需压缩包的临时磁盘空间。
- DataKit 和 Upgrader 离线包携带 sidecar，停止服务前预检、解包前再核验并复制到私有临时文件，解包不再读取可变的原文件。`--download-only` 保存必需安装包及 sidecar 后直接结束，不执行可选 APM/IPDB 安装。
- 未签名旧版本不会被自动接受。原有显式 `DK_ALLOW_V1_FALLBACK=1` 是用户主动选择的独立 1.x 安装链，不受新签名链保护；不可用作校验失败后的回退。

签名不证明构建内容本身无恶意；被攻陷的构建/签名系统仍可能发布合法签名的恶意制品。本次未引入 TUF 或元数据过期机制，不能防止所有冻结更新。共享数据、APM launcher、Java/PHP、Python pip、RUM 工具及容器镜像不在本次数字签名范围内；这些资源仍依赖下载渠道和受控离线分发的可信性。
