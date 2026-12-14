# 进度看板

> 位置：仓库根 `PROGRESS.md`（2026-12-15 用户指示随仓库提交；工作区 `<工作区>/PROGRESS.md` 为指向本文件的符号链接）
> 每项拆成可验证小步，每步 commit；整项完成才把 `[ ]` 改成 `[x]`。

## 阶段 M1 — v0.5.10（服务器管理改名 + sudo 提权）

- [x] M1.1 全仓「纳管」文案改为管理相关表述（服务器管理 / 监控方式 / 添加时间等）
- [x] M1.2 迁移 `0009_sudo_elevate.sql` 与 sudo 提权执行链（SFTP 走 `sudo -n /bin/sh` + `sftp-server` + `NewClientPipe`；容器 / Compose / 包更新 / 日志 / 采集走 `sudo -n /bin/sh`；终端仍以登录用户连接）
- [x] M1.3 App 向导、Web 添加/编辑对话框、OpenAPI 增补 `sudo_elevate` 字段与开关
- [x] M1.4 回归测试与三端验证（gofmt / vet / go test 14 包全绿；flutter analyze 无问题 + 157 测试；tsc + vite build 通过）
- [x] M1.5 在 sanbox 重新提交（原提交 `6f83f24` / `5cada9c` 随旧容器丢失）
- [x] M1.6 推送 main + CI + tag v0.5.10 + Release
- [x] M1.7 用户升级并 `systemctl restart fleetboard`

## 阶段 M2 — v0.5.11（跨机复制，面板中转）

- [x] M2.1 后端：`internal/file/transfer.go` 扫描（单文件 100 MiB / 总量 500 MiB 上限，超限直接报错并提示改用其他方式；跳过符号链接与特殊文件并记录路径）+ 流式复制（同目录临时文件 → rename；覆盖仅允许同类型、不写穿符号链接）+ `internal/api/transfer_handlers.go` 全局串行队列（并发 1）与 3 个接口 + 路由 + OpenAPI
- [x] M2.2 Web / App：文件行动作「复制到其他服务器…」，目标服务器 / 目录 / 文件名表单、覆盖确认框、进度与取消、跳过链接结果展示
- [x] M2.3 三端验证与 sanbox 提交（gofmt / vet / go test 14 包全绿；flutter analyze 无问题 + 157 测试；tsc + vite build 通过；sanbox 提交 `cfee198`，15 文件 +2334/−5）
- [x] M2.4 发版 v0.5.11+27（versionCode 2027）：push main → CI → tag v0.5.11 → Release 并实测 APK
- [x] M2.5 线上 amd1 升级 v0.5.11

## 阶段 M3 — v0.5.12（App 目录长按修复）

- [x] M3.1 App 文件列表长按目录改为弹出操作菜单（点按仍进入目录），目录可走「复制到其他服务器…」
- [x] M3.2 本机验证（flutter analyze 无问题、设计令牌校验通过）与 sanbox 提交（8686878 修复 + a5cdd9d 版本）
- [x] M3.3 发版 v0.5.12+28（versionCode 2028）：push main → CI → tag v0.5.12 → Release 并实测 APK
- [x] M3.4 线上 amd1 升级 v0.5.12（服务端代码无变化，仅版本号）

## 阶段 M4 — v0.5.13（跨机复制目标目录选择）

- [x] M4.1 App / Web 目标目录支持从目标服务器选择：目录弹窗只列子目录（当前路径 + 上一级 + 选择当前目录），失败回退登录目录可重试；App 目标目录输入框加目录图标、Web 加「选择目录」按钮；叠开弹窗 Esc 只关最上层
- [x] M4.2 本机验证与 sanbox 提交（设计令牌 / flutter analyze / flutter test 157 / tsc --noEmit / vite build 全通过；提交 af71eed 功能 + fa8776c 版本 0.5.13+29）
- [x] M4.3 发版 v0.5.13+29（versionCode 2029）：push main → CI → tag v0.5.13 → Release 并实测 APK
- [x] M4.4 线上 amd1 升级 v0.5.13

## 进度日志

| 时间 | 署名 | 完成项 | commit | 备注 |
| --- | --- | --- | --- | --- |
| 2026-12-15 04:02 | workbuddy-agent | M1.1–M1.4（工作树已就绪，待重新提交） | — | sanbox 容器重建后从本机 `/root/work/fb` 同步恢复 |
| 2026-12-15 04:07 | workbuddy-agent | M1.5 在 sanbox 重新提交 | 606f242, 00b6dcc | 功能提交 606f242 + 版本提交 00b6dcc（0.5.10+26，versionCode 2026） |
| 2026-12-15 04:20 | workbuddy-agent | M1.6 推送 main + CI + tag + Release | 606f242/00b6dcc/b9ee250, tag v0.5.10 | CI 49382184557 五 job 全绿；Release 49382669549 两 job 全绿；5 资产；APK aapt 实测 versionCode=2026 versionName=0.5.10 |
| 2026-12-15 04:33 | workbuddy-agent | M1.7 线上 amd1 升级 v0.5.8 → v0.5.10 | 498492f | upgrade.sh 离线升级成功；health 返回 v0.5.10 / schema 0009_sudo_elevate.sql；DB 快照已备份；.env 未改动 |
| 2026-12-15 05:10 | workbuddy-agent | M2.1–M2.3 跨机复制实现 + 三端验证 + sanbox 提交 | cfee198 | 新建看板阶段 M2；15 文件 +2334/−5，钩子校验通过 |
| 2026-12-15 05:25 | workbuddy-agent | M2.4 发版 v0.5.11+27 | 942ca2a/f03fb42, tag v0.5.11 | CI 首轮因裸 fontSize 字号失败 → f03fb42 修复后 CI 49394393863 五 job 全绿；Release 49394870590 两 job 全绿；5 资产；APK aapt 实测 versionCode=2027 versionName=0.5.11 |
| 2026-12-15 05:26 | workbuddy-agent | M2.5 线上 amd1 升级 v0.5.10 → v0.5.11 | 3c6cc10 | upgrade.sh 离线升级成功；health 返回 v0.5.11 / schema 0009_sudo_elevate.sql；DB 快照已备份；.env 未改动 |
| 2026-12-15 05:40 | workbuddy-agent | M3.1–M3.3 App 目录长按修复并发布 v0.5.12 | 8686878/a5cdd9d, tag v0.5.12 | CI 49397975011 五 job 全绿；Release 49398364692 两 job 全绿；5 资产；APK aapt 实测 versionCode=2028 versionName=0.5.12 |
| 2026-12-15 05:47 | workbuddy-agent | M3.4 线上 amd1 升级 v0.5.11 → v0.5.12 | d32f665 | upgrade.sh 离线升级成功；health 返回 v0.5.12 / schema 0009_sudo_elevate.sql；DB 快照已备份；.env 未改动 |
| 2026-12-15 06:03 | workbuddy-agent | M4.1–M4.3 目标目录选择弹窗并发布 v0.5.13 | af71eed/fa8776c, tag v0.5.13 | CI 49403866320 五 job 全绿；Release 49404245070 两 job 全绿；产物 5 个；APK aapt 实测 versionCode=2029 versionName=0.5.13，SHA256 与 sums-android.txt 一致 |
| 2026-12-15 06:12 | workbuddy-agent | M4.4 线上 amd1 升级 v0.5.12 → v0.5.13 | af71eed/fa8776c | upgrade.sh 离线升级成功；health 返回 v0.5.13 / schema 0009_sudo_elevate.sql；DB 快照已备份；.env 未改动；web-dist → v0.5.13 |
