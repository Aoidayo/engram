# 客户端发布

- 数字版本标签（例如 `0.1.0`）触发客户端 Actions，使用标签作为应用版本。当前自动发布仅构建 macOS。
- macOS 生成 Apple Silicon DMG，包含应用和 Applications 快捷入口。默认 ad-hoc 签名，公开分发需要 Developer ID 和公证。
- iOS 暂停发布，仍可用本地构建脚本进行开发测试。
- 保留 `com.engram.client.preview` 应用标识、应用名称和原数据目录。iOS 覆盖安装还要求使用原开发团队及有效签名。版本更新时增加构建号。
- 本地构建目录为仓库下的 `engram-preview/`，安装包不提交到 Git。发布时仅上传各平台安装包。

## 后续

- [x] 版本标签触发构建与发布。
- [x] macOS DMG 添加 Applications 安装入口。
- [ ] 配置 macOS 正式发行签名与公证。
- iOS CI 签名与发布暂缓。
- [ ] 真机覆盖安装与应用数据保留复验。
