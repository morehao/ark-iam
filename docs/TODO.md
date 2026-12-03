# 待办清单（TODO / Backlog）

> 本文记录**尚未实施、但已明确方向**的待办项。与 `docs/design/` 的关系：
> `docs/design/` 记录「已落地且与代码一致」的设计事实；本文记录「还没做、但已经知道要怎么做」的事项。
> 某项落地后，结论收敛进 `docs/design/` 对应文档，并从本文移除。
>
> 维护约定：
> - 这里**只放真实未完成的事项**；已完成、已废弃、被重构取代的条目一律删除（历史结论在 git / `docs/design/` 里找，不在本文留档）。
> - 每项必须有「目标 / 要改的文件 / 验收标准」三要素，便于直接接手执行。
> - 前置条件不满足（依赖别的项或外部决策）的，在「说明」里写清阻塞关系，不单列成过时条目。

---

## 目录

1. [P2 管理台前端的内嵌/挂载](#1-p2-管理台前端的内嵌挂载)
2. [P3 后端相关待办](#2-p3-后端相关待办)
3. [生产运维与上线跟进](#3-生产运维与上线跟进)

---

## 1. P2 管理台前端的内嵌/挂载

### 1.1 现状

管理台前端由 npm 门面包 `@morehao/ark-iam-react`（含 `console` 子路径的 `IamConsoleApp`）提供，Go 侧零 embed / 零静态托管。本项**只保留唯一可行路线 P2-B**：

### 1.2 唯一路线

| 路线 | 做法 | 代价 |
|---|---|---|
| P2-B 依赖门面包 | 宿主项目用 `IamRoutes` / `IamConsoleApp` 自己渲染路由，不需要 embed | 依赖 `@morehao/ark-iam-react` 已发布；真正的「组件级」形态 |

> 说明：P2-A（三前端按 `base` 重建 + Go embed dist）已随 2026-11 分层倒置重构废弃（`MountFrontend` 已删除），不再保留。只有「完全不想改宿主前端代码」时才需要考虑内嵌，届时另立新项。

---

## 2. P3 后端相关待办

| # | 项 | 说明 | 优先级 |
|---|---|---|---|
| S3 | service 构造的 nil 兜底 | 各 `NewXxxSvc` 保留 `if db == nil { db = dbclient.IamDB }`（兼容旧测试）。可在测试全部改为 `testutil.SetupGetter` 后移除 | P3 |

---

## 3. 生产运维与上线跟进

> 背景：`iam.nohowlab.top` 三 Host 已于 2026-12-02 上线（宿主机 nginx 形态 + compose 自带 PG/Redis +
> Let's Encrypt 多域名证书）。当天在服务器上直接 `docker compose build` 触发内存耗尽，整机失联约 40 分钟，
> 因此内存/容量类加固优先。容器内存上限、应用日志轮转、compose 形态正式化均已落地（结论在对应的部署文档里）。

| # | 项 | 目标 | 要改的文件 | 验收标准 | 优先级 |
|---|---|---|---|---|---|
| O2 | **自动备份** | DB + 配置/密钥/证书每日备份、保留 14 天，且**可恢复**。**2026-12-02 决定暂缓**，恢复该项时按本行执行 | 新增 `deploy/scripts/backup.sh`（随 deploy 目录下发）；服务器 crontab 03:20 | 手动执行一次后 `pg_restore --list` 能读出备份内容；`/opt/ark-iam/backup` 按 14 天滚动；每月一次恢复演练 | P0（**暂缓**） |
| O5 | **证书续期演练** | acme.sh 的 cron 与 `--reloadcmd "systemctl reload nginx"` 只在真实续期时才跑，未验证过 | 无需改代码；在服务器执行 `~/.acme.sh/acme.sh --renew -d nohowlab.top --force` 后检查 `ls -l /opt/ark-iam/certs/` 与 nginx 是否 reload 成功 | 证书文件时间戳更新 + `systemctl status nginx` 正常 + 浏览器证书有效期变化 | P2 |
| O6 | **腾讯云侧告警与快照** | 事件发现速度与整盘级兜底 | 腾讯云控制台：自动快照策略（每天/留 7 天）+ 云监控告警（CPU、**内存**、磁盘使用率） | 控制台可见策略已绑定实例；手动触发一次告警验证通知可达 | P2 |
| O7 | **业务开关决策** | 三项能力默认关闭，需业务侧决定是否启用 | `notify`（邮件/短信通道，需 SMTP/短信参数）、`oidc.enforceAppAccess`（应用准入门槛，需先铺数据）、租户自定义域名（D 租户，需 console binding enable 流程 + 按需起 D 专用实例；Host 解析 v3 起常开，已无 `enableHostBinding` 开关可切） | 每项启用后按 `docs/design/configuration-reference.md` §8.5/§10 与 `run-and-deploy.md` §2.5 完成对应验证 | P2 |
