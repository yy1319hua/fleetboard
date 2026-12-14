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

## 进度日志

| 时间 | 署名 | 完成项 | commit | 备注 |
| --- | --- | --- | --- | --- |
| 2026-12-15 04:02 | workbuddy-agent | M1.1–M1.4（工作树已就绪，待重新提交） | — | sanbox 容器重建后从本机 `/root/work/fb` 同步恢复 |
| 2026-12-15 04:07 | workbuddy-agent | M1.5 在 sanbox 重新提交 | 606f242, 00b6dcc | 功能提交 606f242 + 版本提交 00b6dcc（0.5.10+26，versionCode 2026） |
| 2026-12-15 04:20 | workbuddy-agent | M1.6 推送 main + CI + tag + Release | 606f242/00b6dcc/b9ee250, tag v0.5.10 | CI 49382184557 五 job 全绿；Release 49382669549 两 job 全绿；5 资产；APK aapt 实测 versionCode=2026 versionName=0.5.10 |
| 2026-12-15 04:33 | workbuddy-agent | M1.7 线上 amd1 升级 v0.5.8 → v0.5.10 | 498492f | upgrade.sh 离线升级成功；health 返回 v0.5.10 / schema 0009_sudo_elevate.sql；DB 快照已备份；.env 未改动 |
