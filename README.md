# sharelink-manager

Windows 上的 MEGA、OneDrive 企业版和 SharePoint 公开分享文件夹管理器。将多个来源整理为可搜索的目录库，支持目录监控和自动下载。

[下载最新版本](https://github.com/WenHe233/sharelink-manager/releases/latest) · [构建与发布](https://github.com/WenHe233/sharelink-manager/actions/workflows/release.yml) · [更新记录](CHANGELOG.md)

## 下载与使用

从 [Releases](https://github.com/WenHe233/sharelink-manager/releases) 下载 `sharelink-manager.exe`，或解压 Windows x64 便携包后运行。无需安装 Go、Node.js 或数据库服务。

运行环境为 Windows 10／11 x64 和 Microsoft WebView2。程序内嵌 WebView2 安装引导程序；系统缺少运行库时会提示安装。

1. 点击“添加来源”，粘贴公开文件夹链接。多个链接可以每行一个，也可从 TXT 导入。
2. 按“来源 → 文件夹 → 子文件夹”浏览；搜索框检索当前位置及其子目录，在“全部来源”下可跨来源搜索。
3. 勾选文件或文件夹，加入下载队列；也可通过目录行的监控按钮设置自动下载。

详细操作见 [使用说明](docs/使用说明.txt)。

## 功能

- MEGA、OneDrive 企业版和 SharePoint 公开文件夹分享，支持批量导入、链接导出和来源管理。
- 本地 SQLite 索引，目录树、路径定位、中文搜索、文件类型筛选、排序和分页。
- 定时扫描，跟踪新增、移动、重命名和内容变化；读取失败时保留旧索引。
- 目录监控支持关键词或正则筛选、文件名或路径匹配及结果预览，首次默认建立基线，可选择同时下载已有匹配文件。
- 下载路径支持全局模板和监控独立模板，可按分享、网盘、监控名称或日期组织文件，并预览保存位置。
- 下载队列支持暂停、续传、重试和按目标路径去重，默认保留远端目录层级，不覆盖已有文件。
- 临时故障自动重试、服务端等待期限和所有任务共享的下载总限速。
- Windows 托盘后台运行，可记住关闭窗口的选择；启动恢复下载默认关闭。
- MEGA 文件 MAC 校验；OneDrive 内容版本、长度和 QuickXorHash 校验。
- OneDrive 分享密码使用当前 Windows 用户的 DPAPI 加密保存。
- HTTP／HTTPS／SOCKS5 代理，以及默认跟随系统的深浅主题。

## 监控筛选与下载路径

编辑目录监控时填写关键词，每行一个，包含任意一行即可，忽略大小写；勾选“使用正则表达式”后按正则匹配。例如 `(?i)\.(mp4|mkv)$` 只匹配视频扩展名。可匹配文件名或分享内相对路径。预览使用当前本地索引，保存前会检查表达式。

在偏好设置中修改全局路径模板；监控可留空跟随全局设置，也可指定独立模板。下载根目录单独设置，模板填写相对路径，例如：

| 模板 | 用途 |
| --- | --- |
| `{source_name} [{source_id}]/{share_path}/{filename}` | 默认结构，按分享保留目录 |
| `{source_name}/{share_path}/{filename}` | 省略来源 ID |
| `{provider}/{source_name}/{filename}` | 按网盘和分享分类 |
| `{watch_name}/{relative_path}/{filename}` | 按监控名称保留监控内层级 |
| `{date}/{filename}` | 按加入队列的本机日期归档 |
| `{filename}` | 直接保存到下载根目录 |

另有 `{stem}`、`{ext}`、`{year}`、`{month}`、`{day}`。目录变量单独占一级，末尾包含 `{filename}` 或 `{stem}`。完整说明见 [使用说明](docs/使用说明.txt)。路径变化只影响新任务；旧文件不会移动，同名文件会加编号。

## 支持范围

| 来源 | 支持情况 |
| --- | --- |
| MEGA 公开文件夹 | 支持新旧链接格式，需保留解密密钥 |
| OneDrive 企业版／SharePoint | 支持无需账号登录的公开文件夹及分享密码 |
| OneDrive 个人版、组织内部或指定账号分享 | 暂不支持 |
| 单文件分享、受密码保护的 MEGA 分享、账号授权 | 暂不支持 |

自动扫描和监控只在软件运行时执行。收起到托盘后会继续运行，选择退出会保存下载进度。上游分享权限、网络和传输额度仍然适用；OneDrive 分享接口发生变化时可能需要更新适配器。程序未做商业代码签名。

## 数据位置

- 资料库与 WebView2 缓存：`%APPDATA%\sharelink-manager`。
- 默认下载目录：`%USERPROFILE%\Downloads\sharelink-manager`。
- 分享链接、MEGA 解密密钥和索引保存在本机；导出的链接可能包含访问密钥。备份前关闭软件，并另行备份下载内容。
- `--data-dir` 可以指定独立资料库目录。密码加密绑定当前 Windows 用户，换用户或机器后需重新填写。

## 开发与构建

使用 Go + Wails v2、React、TypeScript、Tailwind CSS、Radix 和纯 Go SQLite。前端资源嵌入 EXE，运行时使用系统 WebView2。

需要 Go（版本见 `go.mod`）、Node.js 24、Python 3.13 和 PowerShell 7。在 Windows 上执行：

```powershell
pwsh -File scripts/build.ps1
```

脚本执行依赖安装、前端检查与构建、Go 测试、`go vet`、许可证整理、Windows 编译和发行包校验。输出位于 `release/`。已安装前端依赖时可加 `-SkipInstall`。

单独运行协议与索引测试：

```powershell
go test ./internal/... -count=1
```

原生窗口开发使用 `go run github.com/wailsapp/wails/v2/cmd/wails@v2.17.1 dev`。测试方法见 [验证说明](docs/验证记录.md)。

## 发版

`main` 推送和 Pull Request 会执行 Actions 构建检查。发布时先同步项目版本和更新记录，通过检查后推送同名标签，例如 `v1.1.1`。

也可在 Actions 页面手动运行：填写已有的 `vX.Y.Z` 标签会发布该版本，留空则只构建。工作流先上传草稿附件并下载核验，成功后公开 Release；已发布版本不会被覆盖。

Release 包含 EXE、Windows x64 便携 ZIP、对应源码 ZIP 和 `SHA256SUMS.txt`。源代码包包含工作流、依赖锁文件和构建脚本。

## 许可证与复用

项目按 [AGPL-3.0](LICENSE) 发行。OneDrive 分享适配器复用了 OpenList 的协议代码，QuickXorHash 使用 rclone 的独立实现。固定版本和修改记录见 [UPSTREAM.md](UPSTREAM.md)，依赖许可证见 [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt)。
