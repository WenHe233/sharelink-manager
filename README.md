# sharelink-manager

Windows 上的多网盘公开分享文件夹管理器。将 MEGA、OneDrive（企业版／SharePoint／个人版）、Google Drive、Nextcloud、OpenList 和 WebDAV 等来源聚合为可搜索的本地目录库，支持目录监控、规则筛选和断点续传下载。

[下载最新版本](https://github.com/WenHe233/sharelink-manager/releases/latest) · [构建与发布](https://github.com/WenHe233/sharelink-manager/actions/workflows/release.yml) · [更新记录](CHANGELOG.md)

## 下载与使用

从 [Releases](https://github.com/WenHe233/sharelink-manager/releases) 下载 `sharelink-manager.exe`，或解压 Windows x64 便携包后运行。无需安装 Go、Node.js 或数据库服务。

运行环境为 Windows 10／11 x64 和 Microsoft WebView2。程序内嵌 WebView2 安装引导程序；系统缺少运行库时会提示安装。

1. 点击“添加来源”（或按 `Ctrl + N`，亦可直接拖拽 TXT／文本到窗口），粘贴公开文件夹链接或包含链接与密码的整段文本。
2. 按“来源 → 文件夹 → 子文件夹”浏览；搜索框检索当前位置及其子目录，在“全部来源”下可跨来源搜索，展开“筛选”可按扩展名、排除词、大小区间、时间、未下载状态、网盘和标签精细筛选。
3. 勾选文件或文件夹加入下载队列（支持临时调整保存位置、路径模板与同名策略，或一键以后跳过确认）；也可通过目录监控规则自动追更下载。

详细操作见 [使用说明](docs/使用说明.txt)。

## 功能

- **7 大网盘公开分享**：支持 MEGA、OneDrive 企业版／SharePoint、OneDrive 个人版、Google Drive、Nextcloud／OwnCloud、OpenList 和 WebDAV，支持智能自由文本提取（自动识别同行／下行分享密码）、去重提示、批量导入、链接导出、标签／备注／置顶及取消扫描。
- **本地 SQLite WAL 索引与查重**：读写分离连接池、目录树、路径定位、中文搜索、高级多条件筛选、文件夹后代数量与总大小统计、按大小／名称／时间排序、分页以及跨来源重复文件查找（按内容哈希或文件名+大小）。
- **定时扫描与健康跟踪**：跟踪新增、移动、重命名和内容变化；读取失败时保留旧索引，自动区分瞬态与永久故障并按退避策略调整巡检；支持子目录局部刷新。
- **目录监控 2.0**：独立“目录监控”一级视图，支持包含与排除关键词／正则、文件分类多选、文件大小上下限、文件名或路径匹配及实时命中数量／总字节预览；同一目录支持多条规则，支持批量启用／暂停／检查／删除与规则复制；首次默认建立基线，可选择同时下载已有匹配文件。
- **灵活下载路径模板**：支持全局模板、监控独立模板和单次下载临时覆盖，支持按分享、网盘、监控名称、文件分类、入队日期或文件修改日期组织文件并预览保存位置。
- **断点续传与下载队列**：分页、来源／关键词筛选、“已取消”分组、ETA 剩余时间、快捷限速弹窗、批量恢复／暂停／重试全部失败、按目标路径去重；支持临时故障自动重试、服务端等待期限、全局限速以及内容校验（MEGA MAC、OneDrive QuickXorHash 等）。
- **备份迁移与系统集成**：支持脱敏 JSON 配置导出／导入迁移和 SQLite `VACUUM INTO` 热备份；支持代理连通性测试与一键读取 Windows 系统代理；支持 Windows 托盘后台运行、动态进度提示、气泡通知与开机自启动（HKCU Run）。
- **桌面交互体验**：深浅主题与紧凑／舒适密度即时预览、未保存设置拦截提示、可拖拽调整宽度的侧边栏、右键上下文菜单、窗口状态记忆和完整快捷键支持。

## 监控筛选与下载路径

编辑目录监控时填写包含或排除关键词，每行一个，命中任意一行即可，忽略大小写；勾选“使用正则表达式”后按 Go 正则语法匹配。例如 `(?i)\.(mp4|mkv)$` 只匹配视频扩展名。可叠加文件分类多选与大小上下限，并选择匹配文件名或分享内相对路径。预览基于当前本地索引实时计算命中文件数、总大小与样例。

在偏好设置中修改全局路径模板；监控可留空跟随全局设置，也可指定独立模板。下载根目录单独设置，模板填写相对路径，例如：

| 模板 | 用途 |
| --- | --- |
| `{source_name} [{source_id}]/{share_path}/{filename}` | 默认结构，按分享保留目录 |
| `{source_name}/{share_path}/{filename}` | 省略来源 ID |
| `{provider}/{source_name}/{filename}` | 按网盘和分享分类 |
| `{watch_name}/{relative_path}/{filename}` | 按监控名称保留监控内层级 |
| `{category}/{modified_year}/{filename}` | 按文件分类与修改年份归档 |
| `{date}/{filename}` | 按加入队列的本机日期归档 |
| `{filename}` | 直接保存到下载根目录 |

另有 `{stem}`、`{ext}`、`{year}`、`{month}`、`{day}`、`{modified_date}`、`{modified_month}`。目录变量单独占一级，末尾包含 `{filename}` 或 `{stem}`。完整说明见 [使用说明](docs/使用说明.txt)。路径变化只影响新任务；旧文件不会移动，同名文件默认加编号避让。

## 支持范围

| 来源 | 支持情况 |
| --- | --- |
| MEGA 公开文件夹 | 支持新旧链接格式，需保留 `#` 后的解密密钥，下载完成自动校验 MAC |
| OneDrive 企业版／SharePoint | 支持 `*.sharepoint.com` / `*.sharepoint.cn` 公开文件夹与分享密码，支持子目录刷新与 QuickXorHash 校验 |
| OneDrive 个人版 | 支持 `1drv.ms` 与 `onedrive.live.com` 公开文件夹链接及子目录刷新 |
| Google Drive | 支持 `drive.google.com/drive/folders/...` 公开文件夹；无需 API Key 即可扫描，配置 API Key 可加速完整大目录扫描 |
| Nextcloud／OwnCloud | 支持 `/s/<token>` 公开分享文件夹与分享密码，支持子目录刷新 |
| OpenList | 支持 `openlist://` / `openlists://` 或手动指定类型的 HTTP(S) 目录分享、目录密码与访问令牌 |
| WebDAV | 支持 `webdav://` / `dav://` 或手动指定类型的 HTTP(S) 目录，支持可选 Basic 认证（`用户名:密码`） |
| 组织内部或指定账号分享、单文件链接、受密码保护的 MEGA 分享 | 暂不支持 |

自动扫描和监控只在软件运行时执行。收起到托盘后会继续运行，选择退出会保存下载进度。上游分享权限、网络和传输额度仍然适用；各网盘公开接口发生变化时可能需要更新适配器。程序未做商业代码签名。

## 数据位置

- 资料库与 WebView2 缓存：`%APPDATA%\sharelink-manager`。
- 默认下载目录：`%USERPROFILE%\Downloads\sharelink-manager`。
- 分享链接、MEGA 解密密钥和索引保存在本机；导出的链接可能包含访问密钥。可通过设置页“导出配置 JSON”（自动脱敏密码与凭据）或“数据库热备份（VACUUM INTO）”进行备份，另行备份下载内容。
- `--data-dir` 可以指定独立资料库目录。分享密码、代理密码与 Google Drive API Key 使用当前 Windows 用户的 DPAPI 加密保存，换用户或机器后需重新填写。

## 开发与构建

使用 Go + Wails v2、React、TypeScript、Tailwind CSS v4、Radix 和纯 Go SQLite。前端资源嵌入 EXE，运行时使用系统 WebView2。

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

`main` 推送和 Pull Request 会执行 Actions 构建检查。发布时先同步项目版本和更新记录，通过检查后推送同名标签，例如 `v1.2.0`。

也可在 Actions 页面手动运行：填写已有的 `vX.Y.Z` 标签会发布该版本，留空则只构建。工作流先上传草稿附件并下载核验，成功后公开 Release；已发布版本不会被覆盖。

Release 包含 EXE、Windows x64 便携 ZIP、对应源码 ZIP 和 `SHA256SUMS.txt`。源代码包包含工作流、依赖锁文件和构建脚本。

## 许可证与复用

项目按 [AGPL-3.0](LICENSE) 发行。OneDrive 分享适配器复用了 OpenList 的协议代码，QuickXorHash 使用 rclone 的独立实现。固定版本和修改记录见 [UPSTREAM.md](UPSTREAM.md)，依赖许可证见 [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt)。
