# pikpakdriver

用 Go 编写的非官方 PikPak 网盘命令行工具。可以在终端管理文件、查询容量与会员状态、上传下载、管理离线任务，也可以用 `--json` 接入脚本。命令和输出格式参考 [115driver](https://github.com/holll/115driver)，**无需部署 OpenList**，不读取 115 的账号配置。

> 已用真实账号验证分片上传、秒传、原文件下载和常用文件管理操作。离线任务目前只实测了列表查询。首次写入建议使用独立测试目录，重要数据请先备份。

[快速开始](#快速开始) · [账号与配置](#账号与配置) · [文件管理](#文件管理) · [上传与下载](#上传与下载) · [离线任务](#离线任务) · [脚本接口](#脚本接口) · [常见问题](#常见问题) · [实测范围](#实测范围) · [开发与许可](#开发与许可)

## 快速开始

如需直接集成 Go SDK，在自己的 Go 模块中执行 `go get github.com/holll/pikpakdriver/pkg/pikpak@v0.2.0`。无需安装 CLI。

### 下载预编译程序

从 [GitHub Releases](https://github.com/holll/pikpakdriver/releases/latest) 下载系统对应的压缩包和同一版本的 `SHA256SUMS`，无需安装 Go。选择 **Assets** 下以 `pikpakdriver_` 开头的文件，不是 GitHub 自动生成的 Source code。

| 系统 | Intel / AMD 64 位 | ARM 64 位 |
| --- | --- | --- |
| Linux | `linux_amd64.tar.gz` | `linux_arm64.tar.gz` |
| macOS | `darwin_amd64.tar.gz` | `darwin_arm64.tar.gz`（Apple 芯片） |
| Windows | `windows_amd64.zip` | `windows_arm64.zip` |

以 Linux x86-64 的 `v0.2.0` 为例，在下载目录中校验、解压并检查版本：

```sh
pkg=pikpakdriver_v0.2.0_linux_amd64.tar.gz
grep -F "  $pkg" SHA256SUMS | sha256sum -c - && tar -xzf "$pkg" pikpakdriver
./pikpakdriver version
```

macOS 使用 `shasum -a 256 压缩包文件名`，Windows PowerShell 使用 `Get-FileHash 压缩包文件名 -Algorithm SHA256`。与 `SHA256SUMS` 对应行核对一致后再解压。Windows 请在终端运行 `.\pikpakdriver.exe version`，后续示例中的 `./pikpakdriver` 也替换为 `.\pikpakdriver.exe`。

### 从源码构建（可选）

需要 Go 1.25 或更新版本和 Git。以下示例在类 Unix 终端中运行。

```sh
git clone https://github.com/holll/pikpakdriver.git
cd pikpakdriver
go build -trimpath -o pikpakdriver ./cmd/pikpakdriver
./pikpakdriver --help
```

### 首次登录

按提示输入邮箱和密码，密码不会回显。先用小范围只读请求确认会话可用：

```sh
./pikpakdriver login
./pikpakdriver --no-retry ls / -l --limit 5
```

后续直接使用已保存的会话，无需每次登录。想在任意目录调用，可执行 `go install ./cmd/pikpakdriver`，将 `GOBIN`（默认通常为 `$(go env GOPATH)/bin`）加入 `PATH`，之后省略示例中的 `./`。

## 账号与配置

```sh
./pikpakdriver whoami              # 账号 ID、邮箱和昵称
./pikpakdriver info                # 已用、总容量和回收站占用，单位为字节
./pikpakdriver vip                 # 会员类型、状态和到期时间
./pikpakdriver config list         # 本地配置路径、默认账号和已登录账号名
./pikpakdriver login --profile work
./pikpakdriver --profile work ls / # 仅本次使用 work
./pikpakdriver config use work     # 切换后续命令的默认账号
```

| 全局选项 | 用途 |
| --- | --- |
| `--profile NAME` | 临时指定账号。新配置的默认名称为 `main`。 |
| `--config PATH` | 指定配置文件，默认是 `~/.pikpakdriver/config.json`。登录和后续命令应指向同一文件。 |
| `--json` | 业务命令输出单个 JSON 对象，不进行交互式人机验证。 |
| `--no-retry` | 业务请求认证失败时不自动刷新或重放。不禁止请求前的验证初始化、路径解析或正常分页，不代表整个命令只发一个 HTTP 请求。 |
| `--help` | 查看用法，例如 `./pikpakdriver offline add --help`。 |

### 非交互登录与安全

`login` 支持两种凭据来源，任选一种，由密钥管理器注入环境变量后执行 `./pikpakdriver login --json`：

- 邮箱与密码：`PIKPAK_EMAIL` 和 `PIKPAK_PASSWORD`。也可通过 `--email` 指定邮箱。
- Web 客户端刷新令牌：`PIKPAK_REFRESH_TOKEN`。不要与密码或 `--email` 混用。

登录成功后移除凭据环境变量。刷新令牌可能轮换，不要在多个客户端间共享同一令牌。

**密码不写盘，但配置文件中的会话令牌为明文。** Unix 下新建配置目录和文件的权限分别为 `0700`、`0600`。请将配置放在仓库之外，不要上传配置、验证链接、临时直链或带有私人文件名的完整日志。

### 单独设置代理（v0.2.0 起）

```sh
PIKPAKDRIVER_PROXY=http://127.0.0.1:7890 ./pikpakdriver ls /
PIKPAKDRIVER_PROXY=socks5h://127.0.0.1:1080 ./pikpakdriver download /note.txt .
PIKPAKDRIVER_PROXY=direct ./pikpakdriver info
```

- 未设置或留空：使用 Go 默认网络策略，包括 `HTTPS_PROXY` 和 `NO_PROXY`。`direct` 强制直连。
- 指定 `http://`、`https://`、`socks5://` 或 `socks5h://` 代理时，优先于环境代理及 `NO_PROXY`，覆盖登录、令牌刷新、网盘 API、CDN 下载和 OSS 上传。代理失效时不会切回直连。浏览器内的人工验证不受此设置控制。
- 认证代理支持 `协议://用户名:密码@主机:端口`，特殊字符请做 URL 编码。不要把真实代理凭据写入命令历史、脚本或日志；建议由密钥管理器注入。代理不会写入 CLI 账号配置。以上变量仅作用于独立 CLI，不自动应用于使用 SDK 的服务。

## 文件管理

远端路径从 `/` 开始，按大小写精确匹配，不接受 `.`、`..`。含空格的路径请用引号包裹。若同一目录下有重名项，用 `ls -l` 查看 ID，再以 `id:文件ID` 代替已有文件或目录的整个路径；`mkdir` 需要新路径。

```sh
./pikpakdriver ls / -l --limit 20 --offset 0
./pikpakdriver stat '/资料/会议记录.txt'
./pikpakdriver stat 'id:替换为实际文件ID'
./pikpakdriver search '会议' -d '/资料' --limit 20 --max-dirs 50
```

- `ls` 默认返回 100 项，`--limit` 可设为 1–500。下一页使用上次输出的 `next_offset`；文本模式会在标准错误流提示下一页偏移量。
- 为避免误操作，按路径查找会检查父目录的所有分页。已知 ID 时可减少查找请求。
- `search` 在客户端逐目录搜索，名称匹配不区分大小写。默认最多访问 100 个目录、返回 30 项。`truncated: true` 表示结果可能不完整。

以下是独立的写操作示例，执行前请替换路径并确认目标：

```sh
./pikpakdriver mkdir -p '/资料/归档'
./pikpakdriver cp '/资料/会议记录.txt' '/资料/归档'
./pikpakdriver mv '/资料/照片' '/资料/归档'
./pikpakdriver rename '/资料/草稿.txt' '定稿.txt'
./pikpakdriver rm '/资料/不再需要.txt'
```

`cp` 和 `mv` 的目标是已有目录；返回成功表示已提交，服务端可能异步完成。`rename` 的第二个参数是新名称，不是完整路径。`rm` 移到回收站，不永久删除，拒绝操作根目录。**文件不要求确认**；目录默认要求确认，`-f` 跳过确认，在 JSON 模式下删除目录必须明确加 `-f`。

## 上传与下载

```sh
./pikpakdriver upload ./note.txt ./photos '/资料'
./pikpakdriver download '/资料/note.txt' ./note-copy.txt --timeout 30m
./pikpakdriver link '/资料/note.txt'
```

- **上传**：最后一个参数为已有远端目录，前面可传多个本地文件或目录。递归上传保留目录名，包括隐藏文件；遇到符号链接或特殊文件会报错。先计算 GCID 尝试秒传，未命中时使用 OSS，超过 10 MiB 使用串行分片。遇错停止，已成功的文件不会回滚。暂不支持断点续传。
- **下载**：仅下载单个原文件，目标为已有目录或新文件名，不覆盖已有文件。先写同目录临时文件，检查大小后通过硬链接发布，因此目标文件系统需支持硬链接。默认总超时 `2h`，`--timeout 0` 取消总超时。
- **直链**：`link` 输出临时原文件 URL，可能包含访问凭据，不要写入公开日志。

### 在 Go 服务中使用（v0.2.0 起）

保留原 `pikpak.New`、`Download`、`Upload`。服务可用 `NewWithTransport(session, save, rt)` 为每个账号传入独立的 `http.RoundTripper`，无需修改进程级默认代理。每个客户端应串行使用。

```go
c := pikpak.NewWithTransport(session, save, rt)
req, cdn, err := c.DownloadRequest(ctx, remotePath)
if err != nil { return err }
// req.URL 是临时直链，尚未读取正文。请保留返回的请求头和客户端策略。
resp, err := cdn.Do(req)
if err != nil { return errors.New("下载连接失败") } // 原始错误可能包含签名
defer resp.Body.Close()
if resp.StatusCode != http.StatusOK { return fmt.Errorf("下载 HTTP %d", resp.StatusCode) }
// 由调用方将 resp.Body 落盘并校验内容；成功后再执行上传。
```

`UploadWithProgress(ctx, paths, dest, func(local string, n int64) { ... })` 按文件报告 OSS 已读取的累计有效字节，分片连续计数；GCID 计算和秒传不产生上传字节。回调须简短、线程安全，不得重入客户端。读完字节不代表服务端已确认上传，请检查方法返回值。请勿记录、存储或公开带签名的链接。

## 离线任务

```sh
./pikpakdriver offline list
./pikpakdriver offline add 'https://example.org/data.zip' -d '/资料' --name data.zip
./pikpakdriver offline rm '替换为实际任务ID'
```

请将示例 URL 替换为自己有权下载的 HTTP(S) 或 `magnet:?xt=...` 链接。目标目录默认为 `/`。任务创建成功不代表下载完成，可用 `offline list` 查看进度。`offline rm` 只移除指定任务，保留网盘文件。

## 脚本接口

业务命令使用 `--json` 时，标准输出是单个 JSON 对象。空目录示例：

```json
{"success":true,"code":0,"data":{"path":"/","files":[],"offset":0,"limit":100,"has_more":false,"next_offset":0}}
```

下面的 Bash 示例依赖 `jq`，只读取一页。先判断 CLI 的退出状态，避免把认证失败误判为空目录：

```bash
if result=$(./pikpakdriver --json --no-retry ls / --limit 20); then
  jq -r '.data.files[] | [.file_id, .name, .size] | @tsv' <<<"$result"
else
  status=$?
  jq -r '.error' <<<"$result" >&2
  exit "$status"
fi
```

失败时 `success` 为 `false`，`error` 给出错误信息。批量上传中途失败时可检查 `data.uploaded` 中已完成的项目，避免重复上传。`code` 是 CLI 退出码，不是 PikPak 服务端的 `error_code`。

| 退出码 | 含义 |
| ---: | --- |
| 0 | 成功 |
| 1 | 一般错误 |
| 2 | 登录或验证失败 |
| 3 | 远端路径不存在 |
| 4 | 网络错误或超时 |
| 5 | 参数错误或缺少必要确认 |

`--help` 和 `--version` 输出文本；脚本读取版本时用 `./pikpakdriver version --json`。

## 常见问题

**登录成功，为什么上传仍然返回 `captcha_invalid`？**

身份令牌与验证令牌不同。OpenList 的 [PikPak 驱动](https://github.com/OpenListTeam/OpenList/blob/b3061d87af4a3d1c0cf35f93f1634cd5e5c55f12/drivers/pikpak/util.go#L208-L231) 将错误码 `9` 按验证令牌过期处理。它本身不能证明密码错误、账号被封禁或必须手动解验证码。

参考 [OpenList PR #2241](https://github.com/OpenListTeam/OpenList/pull/2241)，客户端按以下规则管理验证令牌：

- 服务端返回正数 `expires_in` 时，按秒计算绝对到期时间，随账号保存为 `captcha_expires_at`（Unix 秒）。下次请求时，剩余有效期不超过 10 秒就先重新初始化，不向业务接口发送旧令牌。
- **从旧版升级无需重新登录**。没有到期时间的旧配置会在下一次业务请求前重新初始化验证令牌。若服务端未提供有效期或返回零，仅在当前 CLI 进程内复用该令牌。
- 收到错误码 `9` 时清除被拒绝的令牌和到期时间；默认仅对明确失效的缓存令牌尝试一次验证更新。`--no-retry` 禁止失败后重放，但不会阻止请求前的有效期检查。遇到其他 `captcha_invalid`（如 `4002`）、限流或服务端 5xx 时，不自动重放。
- 错误提示只提取 `error_description` 中可识别的原因，不打印包含账号信息或链接的原文。请勿循环重试，尤其不要反复登录或提交写操作。

实测中，部分上传初始化请求在更新验证令牌并重试一次后成功，文件数据没有重复上传。这不能证明所有 `captcha_invalid` 都能通过重试解决。使用 `--no-retry` 时，遇到同样的错误会直接停止。

**提示需要人机验证怎么办？**

暂停自动化任务。若交互终端显示验证链接，请在浏览器中手动完成验证后回到终端按回车。`--json` 不显示交互验证链接。若提示操作频繁，请停止请求，稍后通过官方客户端确认账号状态。

**提示会话已被其他进程更新怎么办？**

程序在写入配置时加短时文件锁并原子替换配置，不会覆盖检测到的其他进程更新。避免并发刷新同一账号。写操作报错后先确认远端结果，再决定是否重新提交。

## 实测范围

以下为单个真实账号的联调结果，文件传输和管理测试使用 [579de1c](https://github.com/holll/pikpakdriver/commit/579de1c2796d08359881ea45bca7f28c1a952b7c) 的业务代码及独立测试目录。测试只统计请求阶段、次数和状态，不把验证链接或账号数据写入报告。

| 场景 | 验证结果 |
| --- | --- |
| 会话与查询 | 登录、复用会话、查询账号、容量、会员状态和离线任务列表成功。 |
| 目录与搜索 | 创建目录、列出目录、按 ID 查询成功。两级目录递归上传保留了中文和空格；限定范围、不区分大小写的搜索命中两个文件和一个子目录。 |
| 上传与下载 | 8 KiB 随机文件走普通 OSS 上传；20 MiB 随机文件拆为 16 MiB 和 4 MiB 两片上传并合并。两个文件下载后均通过 SHA-256 和逐字节比对。 |
| 秒传 | 将同一份 20 MiB 文件换名再次上传，`rapid` 为 `true`，没有发出 OSS 请求。两个远端文件 ID 不同、GCID 相同。 |
| 复制、重命名、移动 | 副本获得独立 ID；重命名和移动后 ID 与 GCID 不变。核对了来源和目标目录，原文件保留。 |
| 回收站 | 单个文件和非空测试目录均已移入回收站，重新列出父目录确认测试子目录已移除。 |

尚未实测 `offline add` 和 `offline rm`。20 MiB 样本用于验证分片流程，不代表已验证超大文件、长时间传输或中断恢复。

## 开发与许可

```sh
go test -race -cover ./...
go vet ./...
go mod verify
```

测试使用模拟 HTTP 响应和临时配置，不需要真实账号。命令行入口在 [cmd/pikpakdriver](cmd/pikpakdriver)，命令和配置管理在 [internal/cli](internal/cli)，网盘 API、路径解析、任务与传输在 [pkg/pikpak](pkg/pikpak)。

[GitHub Actions](https://github.com/holll/pikpakdriver/actions/workflows/release.yml) 在 PR 和 `main` 推送时运行测试及六平台交叉构建。推送 `v主版本.次版本.修订号` 标签时，只有全部检查通过才会发布 GitHub Release。可在 Linux 上用 `bash scripts/build-release.sh v0.2.0 dist` 测试打包（需 Python 3、GNU coreutils 和空的输出目录）；本地脚本不会发布版本。

本项目采用 [GNU AGPL v3.0](LICENSE)。Web 协议参数、验证流程、网盘与离线请求、上传端点处理参考并适配自 [OpenListTeam/OpenList 的 PikPak 驱动](https://github.com/OpenListTeam/OpenList/tree/b3061d87af4a3d1c0cf35f93f1634cd5e5c55f12/drivers/pikpak)，GCID 算法参考 [OpenList 的实现](https://github.com/OpenListTeam/OpenList/blob/b3061d87af4a3d1c0cf35f93f1634cd5e5c55f12/pkg/utils/hash/gcid.go)。感谢上游贡献者。本项目与 PikPak 官方无隶属关系。
