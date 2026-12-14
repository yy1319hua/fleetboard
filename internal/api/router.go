package api

import (
	"database/sql"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yy1319hua/fleetboard/internal/settings"
	"github.com/yy1319hua/fleetboard/internal/sshpool"
)

// RouterOptions 是构建路由所需的运行期信息。
type RouterOptions struct {
	Version      string // 服务版本
	Schema       string // 当前数据库迁移版本
	DB           *sql.DB
	JWTSecret    string
	MasterKey    string // 凭据加密主密钥（KEY）
	Pool         *sshpool.Pool
	Settings     *settings.Store // 运行期设置（M8.1b；nil 时设置端点返回 500）
	Port         int             // 只读展示用（M8.1c）
	ComposeRoots []string        // compose 文件可读写根目录白名单（空=内置默认）
	WebDir       string          // 前端构建产物目录（web/dist）；空或不存在则不托管静态资源
	Upgrade      *UpgradeWiring  // 面板自更新装配；nil=按环境变量自建（默认关闭）
}

// NewRouter 构建 HTTP 路由。
func NewRouter(opts RouterOptions) *gin.Engine {
	// 未显式指定 GIN_MODE 时默认 release，避免生产打印 debug 路由信息。
	if os.Getenv("GIN_MODE") == "" && gin.Mode() == gin.DebugMode {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(slowRequestLogger())

	// 登录失败退避：进程内单实例，按「用户名 + IP」计数。
	loginGuard := newLoginGuard()

	// 公开端点
	r.GET("/api/health", func(c *gin.Context) {
		data := gin.H{
			"status":  "ok",
			"version": opts.Version,
			"schema":  opts.Schema,
		}
		if opts.Settings != nil {
			data["config_rev"] = opts.Settings.Rev()
		}
		OK(c, data)
	})
	r.POST("/api/login", loginHandler(opts.DB, opts.JWTSecret, loginGuard))
	r.POST("/api/refresh", refreshHandler(opts.DB, opts.JWTSecret))

	// WebSocket 日志流：浏览器无法自带 Authorization 头，改由 handler 内
	// 校验「Authorization 或一次性 ticket」。故该路由不放入鉴权组。
	r.GET("/api/servers/:id/containers/:cid/logs",
		containerLogsHandler(opts.DB, opts.MasterKey, opts.JWTSecret, opts.Pool))

	// 交互式终端同样是 WebSocket，握手阶段要读 Authorization 头（App 直连），
	// 因此与日志流一样放在鉴权组之外，由 handler 自己验令牌。
	r.GET("/api/servers/:id/terminal",
		serverTerminalHandler(opts.DB, opts.MasterKey, opts.JWTSecret))

	// 需鉴权端点
	authed := r.Group("/api", JWTAuth(opts.JWTSecret, opts.DB), AuditMiddleware(opts.DB))

	// 幂等回放（M7）：仅覆盖「一次点击 = 一次副作用」的动作接口。
	// 刻意不挂 /packages/update：它需要复用 job 并重新接上 SSE，回放会丢掉续接能力。
	idem := authed.Group("", Idempotency(60*time.Second))
	authed.GET("/me", meHandler(opts.DB))
	authed.GET("/audit", listAuditHandler(opts.DB))

	// 首屏聚合（M9.0b）：服务器列表 + 各机最新指标 + 未读告警 + 版本/schema/ver
	authed.GET("/bootstrap", bootstrapHandler(opts))

	// 服务器管理
	authed.GET("/servers", listServersHandler(opts.DB))
	authed.POST("/servers", createServerHandler(opts.DB, opts.MasterKey, opts.Pool))
	// 连接预检：连不上就不落库，所以必须先于「创建」可用，且不需要 id。
	authed.POST("/servers/probe", probeServerHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id", getServerHandler(opts.DB))
	authed.PUT("/servers/:id", updateServerHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.DELETE("/servers/:id", deleteServerHandler(opts.DB))
	authed.POST("/servers/:id/test", testServerHandler(opts.DB, opts.MasterKey, opts.Pool))
	// 已保存机器的体检：采配置 + 探 Docker/sftp。只在首次添加和用户点刷新时调。
	authed.POST("/servers/:id/probe", serverProbeHandler(opts.DB, opts.MasterKey, opts.Pool))
	// 仅保存机器的按需采样：点一次连一次，不后台轮询。
	authed.POST("/servers/:id/sample", sampleServerHandler(opts.DB, opts.MasterKey, opts.Pool))

	// Docker 管理
	authed.GET("/servers/:id/containers", listContainersHandler(opts.DB, opts.MasterKey, opts.Pool))
	idem.POST("/servers/:id/containers/:cid/actions", containerActionHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/containers/:cid/logs-ticket", logsTicketHandler(opts.JWTSecret))
	authed.GET("/servers/:id/images", listImagesHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/images/pull", pullImageHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.DELETE("/servers/:id/images/:imageId", removeImageHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/networks", listNetworksHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/volumes", listVolumesHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.DELETE("/servers/:id/volumes/:name", removeVolumeHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/docker/df", dockerDFHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/docker/unused-volumes", unusedVolumesHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/docker/prune", pruneDockerHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/container-stats", containerStatsHandler(opts.DB, opts.MasterKey, opts.Pool))

	// 设置面（M8.1b/M8.1c）
	authed.GET("/settings", getSettingsHandler(opts.Settings, opts.MasterKey, opts.Port))
	authed.PUT("/settings", putSettingsHandler(opts.Settings, opts.MasterKey, opts.Port))
	authed.POST("/settings/test-channel", testChannelHandler(opts.Settings))
	authed.POST("/settings/actions/revoke-sessions", revokeSessionsHandler(opts.DB))
	authed.POST("/auth/change-password", changePasswordHandler(opts.DB, opts.JWTSecret))
	authed.POST("/auth/change-username", changeUsernameHandler(opts.DB))

	// 监控
	authed.GET("/servers/:id/metrics", metricsHandler(opts.DB))
	authed.GET("/servers/:id/metrics/latest", latestMetricHandler(opts.DB))
	// 主机静态配置（CPU 型号/核数、内存总量、磁盘挂载点、系统与内核）
	authed.GET("/servers/:id/facts", serverFactsHandler(opts.DB))

	// 告警规则
	authed.GET("/alert-rules", listAlertRulesHandler(opts.DB))
	authed.POST("/alert-rules", createAlertRuleHandler(opts.DB))
	authed.PUT("/alert-rules/:id", updateAlertRuleHandler(opts.DB))
	authed.DELETE("/alert-rules/:id", deleteAlertRuleHandler(opts.DB))

	// 通知中心
	authed.GET("/alerts", listAlertsHandler(opts.DB))
	authed.POST("/alerts/:id/read", markAlertReadHandler(opts.DB))

	// 文件管理
	authed.GET("/servers/:id/files", listFilesHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/files/download", downloadFileHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/files/upload", uploadFileHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/files/content", getContentHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.PUT("/servers/:id/files/content", putContentHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/files/rename", renameFileHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.POST("/servers/:id/files/copy", copyFileHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.DELETE("/servers/:id/files", deleteFileHandler(opts.DB, opts.MasterKey, opts.Pool))
	authed.GET("/servers/:id/files/stat", statFileHandler(opts.DB, opts.MasterKey, opts.Pool))

	// 跨机复制（面板中转，全局串行队列）：源/目标两端都由面板连接
	transferMgr := newTransferManager(opts.DB, opts.MasterKey, opts.Pool)
	authed.POST("/files/transfer", createTransferHandler(transferMgr))
	authed.GET("/files/transfer/:job_id", getTransferHandler(transferMgr))
	authed.POST("/files/transfer/:job_id/cancel", cancelTransferHandler(transferMgr))

	// Compose 配置管理
	// compose.roots 白名单每请求解析：settings 有值用 settings（热生效），否则回落启动配置
	composeRoots := func() []string {
		if opts.Settings != nil {
			if v := strings.TrimSpace(opts.Settings.GetOr("compose.roots", "")); v != "" {
				return strings.Split(v, ",")
			}
		}
		return opts.ComposeRoots
	}
	authed.GET("/servers/:id/compose", listComposeHandler(opts.DB, opts.MasterKey, opts.Pool, composeRoots))
	authed.GET("/servers/:id/compose/content", getComposeContentHandler(opts.DB, opts.MasterKey, opts.Pool, composeRoots))
	authed.PUT("/servers/:id/compose/content", putComposeContentHandler(opts.DB, opts.MasterKey, opts.Pool, composeRoots))
	idem.POST("/servers/:id/compose/actions", composeActionHandler(opts.DB, opts.MasterKey, opts.Pool, composeRoots))

	// 面板自更新（M7）：App 与 Web 共用，开关关闭时 POST/status 显式 404
	upSvc := newUpgradeService(opts.Version, opts.Upgrade)
	authed.GET("/system/upgrade", systemUpgradeInfoHandler(upSvc, opts.DB))
	authed.POST("/system/upgrade", triggerUpgradeHandler(upSvc, opts.DB))
	authed.GET("/system/upgrade/status", systemUpgradeStatusHandler(upSvc, opts.DB))
	authed.GET("/system/upgrades", upgradeHistoryHandler(upSvc, opts.DB))

	// 后台任务（M9.0b）：查询 / 取消软件包升级等异步任务
	authed.GET("/jobs/:id", jobGetHandler())
	authed.DELETE("/jobs/:id", jobDeleteHandler())

	// 软件包更新（SSE 流式 + 202 双通道，M9.0b）
	authed.POST("/servers/:id/packages/update", packageUpdateHandler(opts.DB, opts.MasterKey, opts.Pool))

	// 前端静态资源（web/dist），SPA 回退；目录缺失时静默跳过
	registerWebStatic(r, opts.WebDir)

	return r
}
