# 源码来源与修改

项目按 AGPL-3.0 发行，许可证见 LICENSE。

- OneDrive 分享协议适配自 OpenListTeam/OpenList 的 `drivers/onedrive_sharelink`，固定提交 `31ae0f5bc93e2a6d80a808ebc718a4235dfd24e2`，AGPL-3.0。复用分享会话、密码表单、GraphQL 目录读取、RenderListDataAsStream 分页及下载地址解析。改为本项目的数据类型和 HTTP 客户端，增加有界重试、完整扫描提交、版本检测及下载校验；不包含上游上传或服务器功能。
- `internal/quickxorhash/quickxorhash.go` 来自 rclone v1.75.2 的 `backend/onedrive/quickxorhash/quickxorhash.go`。保留原文件的 BSD Zero Clause 声明及 rclone 许可，算法不作改动。
- 其他依赖的许可证见 THIRD_PARTY_NOTICES.txt。发行源码包包含对应版本的代码、依赖锁文件和构建脚本。

上游链接：

- https://github.com/OpenListTeam/OpenList/tree/31ae0f5bc93e2a6d80a808ebc718a4235dfd24e2/drivers/onedrive_sharelink
- https://github.com/rclone/rclone/tree/v1.75.2/backend/onedrive/quickxorhash
