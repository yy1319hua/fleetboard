-- 0009_sudo_elevate.sql 每台服务器独立的 sudo 提权开关
--
-- 默认 0 = 关闭，保持既有行为（所有命令以 SSH 登录用户身份执行）。
-- 1 = 后端在执行需要特权的操作（Docker / Compose / 包更新 / SFTP）时加
-- `sudo -n`（免密 sudo），适用于以普通用户（如 ubuntu）登录但具备免密 sudo 的机器。
-- 终端会话仍以登录用户身份连接，用户可在终端内自行 `sudo -i`。
ALTER TABLE servers ADD COLUMN sudo_elevate INTEGER NOT NULL DEFAULT 0;
