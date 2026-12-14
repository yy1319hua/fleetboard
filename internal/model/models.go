package model

import "time"

// Server 被管服务器元信息。ssh_user 支持每服务器独立（默认 root）。
type Server struct {
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Host             string     `json:"host"`
	Port             int        `json:"port"`
	SSHUser          string     `json:"ssh_user"`
	AuthMethod       string     `json:"auth_method"`       // "password" | "key"
	ConnectionStatus string     `json:"connection_status"` // "online" | "offline" | "unknown"
	LastHeartbeat    *time.Time `json:"last_heartbeat"`
	Tags             string     `json:"tags"`
	// MonitorEnabled 为 false = 「仅保存」：不进后台采集循环，不写指标、不评估告警。
	// 用户手动操作（终端 / 文件 / 容器 / 测试连接）不受影响。
	MonitorEnabled bool `json:"monitor_enabled"`
	// SudoElevate 为 true = 需要特权的远端操作以 `sudo -n`（免密 sudo）执行，
	// 适用于普通用户登录但具备免密 sudo 的机器。终端仍以登录用户身份连接。
	SudoElevate bool      `json:"sudo_elevate"`
	CreatedAt   time.Time `json:"created_at"`
}

// SSHCredential 与 Server 一对一，私钥经 AES-256-GCM 加密存储，绝不落明文。
type SSHCredential struct {
	ID          int64  `json:"-"`
	ServerID    int64  `json:"-"`
	AuthMethod  string `json:"-"`
	PasswordEnc string `json:"-"` // 加密后的口令
	KeyEnc      string `json:"-"` // 加密后的私钥
	KeyPassEnc  string `json:"-"` // 加密后的私钥口令（可选）
}

// User 单人使用，但保留账户模型以便将来扩展。
type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	TokenVer     int64     `json:"-"` // JWT ver epoch：改密/注销时自增，旧 token 全失效
	CreatedAt    time.Time `json:"created_at"`
}

// OperationLog 全量操作审计：谁、对哪台、干了什么、结果。
type OperationLog struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	ServerID  *int64    `json:"server_id"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	Result    string    `json:"result"` // "ok" | "fail"
	CreatedAt time.Time `json:"created_at"`
}

// Setting 全局键值配置（pushplus_token 等敏感值加密存储）。
type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ServerMetric 时序采样点（server_metrics），按 (server_id, ts) 建复合索引。
type ServerMetric struct {
	ID       int64     `json:"id"`
	ServerID int64     `json:"server_id"`
	TS       time.Time `json:"ts"`
	CPUPct   float64   `json:"cpu_pct"`
	MemPct   float64   `json:"mem_pct"`
	DiskPct  float64   `json:"disk_pct"`
	Load1    float64   `json:"load1"`
	NetIn    float64   `json:"net_in_kbps"`
	NetOut   float64   `json:"net_out_kbps"`
}

// AlertRule 阈值报警规则，server_id 为 NULL 表示全局。
type AlertRule struct {
	ID             int64     `json:"id"`
	ServerID       *int64    `json:"server_id"`
	Metric         string    `json:"metric"`   // cpu_pct|mem_pct|disk_pct|offline
	Operator       string    `json:"operator"` // >|<|=
	Threshold      float64   `json:"threshold"`
	Severity       string    `json:"severity"` // info|warn|critical
	Enabled        bool      `json:"enabled"`
	NotifyChannels string    `json:"notify_channels"` // 如 "inapp,pushplus"
	CreatedAt      time.Time `json:"created_at"`
}

// AlertEvent 通知中心收件箱条目。
type AlertEvent struct {
	ID        int64     `json:"id"`
	ServerID  *int64    `json:"server_id"`
	RuleID    *int64    `json:"rule_id"`
	Severity  string    `json:"severity"`
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	IsRead    bool      `json:"is_read"`
	CreatedAt time.Time `json:"created_at"`
}

// DiskUsage 一个挂载点的磁盘占用（server_facts.disks_json 的元素）。
type DiskUsage struct {
	Device  string  `json:"device"`
	Mount   string  `json:"mount"`
	TotalKB int64   `json:"total_kb"`
	UsedKB  int64   `json:"used_kb"`
	AvailKB int64   `json:"avail_kb"`
	UsedPct float64 `json:"used_pct"` // 已去掉 df 的百分号
}

// ServerFacts 主机静态配置（server_facts 一行）。
//
// 与 ServerMetric 的区别：这是「这台机器是什么样」，每小时刷新一次；
// 那是「这台机器现在怎么样」，30 秒一条。概览的「系统配置」卡只读这里。
type ServerFacts struct {
	ServerID    int64       `json:"server_id"`
	CPUModel    string      `json:"cpu_model"`
	CPUCores    int         `json:"cpu_cores"`
	MemTotalKB  int64       `json:"mem_total_kb"`
	SwapTotalKB int64       `json:"swap_total_kb"`
	OSName      string      `json:"os_name"`
	Kernel      string      `json:"kernel"`
	Arch        string      `json:"arch"`
	Hostname    string      `json:"hostname"`
	UptimeSec   int64       `json:"uptime_sec"`
	Virt        string      `json:"virt"`
	Disks       []DiskUsage `json:"disks"`
	// HasDocker / HasSFTP 三态：-1 未检测、0 不支持、1 支持。
	// 只在首次添加（或手动刷新）时探测一次——目标机装了什么不会自己变，
	// 每次打开详情页都连一次去问，对限制并发的主机是纯负担。
	HasDocker   int        `json:"has_docker"`
	HasSFTP     int        `json:"has_sftp"`
	ProbedAt    *time.Time `json:"probed_at"`
	CollectedAt time.Time  `json:"collected_at"`
}

// UpgradeRecord 面板自更新历史（system_upgrades 一行）。
// 字段与表列一一对齐：status 取值 in_progress|done|failed|rolled_back|interrupted。
type UpgradeRecord struct {
	ID          int64      `json:"id"`
	FromVersion string     `json:"from_version"`
	ToVersion   string     `json:"to_version"`
	Status      string     `json:"status"`
	StartedAt   time.Time  `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	DurationMs  int64      `json:"duration_ms"`
	ErrorCode   string     `json:"error_code"`
	TriggeredBy *int64     `json:"triggered_by"`
	LogPath     string     `json:"log_path"`
}
