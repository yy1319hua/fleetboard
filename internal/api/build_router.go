package api

import (
	"context"
	"database/sql"
	"log"
	"os"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yy1319hua/fleetboard/internal/alert"
	"github.com/yy1319hua/fleetboard/internal/config"
	"github.com/yy1319hua/fleetboard/internal/db"
	"github.com/yy1319hua/fleetboard/internal/model"
	"github.com/yy1319hua/fleetboard/internal/monitor"
	"github.com/yy1319hua/fleetboard/internal/settings"
	"github.com/yy1319hua/fleetboard/internal/sshpool"
	"golang.org/x/sync/errgroup"
)

// BuildVersion 由 main 在启动时从 -ldflags 注入，供 /api/bootstrap 与 /api/health 返回。
var BuildVersion = "dev"

// 后台服务与资源句柄，供 StopBackground 优雅退出时释放。
var (
	bgStop chan struct{}
	bgDB   *sql.DB
	bgPool *sshpool.Pool
)

// BuildRouter 构建完整 HTTP 引擎（含配置加载、数据库、设置、连接池与后台服务），
// 但不调用 r.Run()/ListenAndServe，便于契约测试复用同一引擎。
//
// 面板自更新按环境变量自建装配；生产路径走 BuildRouterWithUpgrade 注入 main 装配好的管理器。
func BuildRouter() *gin.Engine { return buildRouter(nil) }

// BuildRouterWithUpgrade 同 BuildRouter，但使用外部装配好的自更新依赖
// （main 用它注入 upgrade.NewManager 的结果；wiring 为 nil 时回退自建）。
func BuildRouterWithUpgrade(w *UpgradeWiring) *gin.Engine { return buildRouter(w) }

func buildRouter(wiring *UpgradeWiring) *gin.Engine {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置加载失败: %v", err)
	}
	if err := cfg.EnsureDataDir(); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}

	d, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("数据库初始化失败: %v", err)
	}

	store, err := settings.Load(d, cfg.Key)
	if err != nil {
		log.Fatalf("加载设置失败: %v", err)
	}
	if jwtSecret, ok, err := store.Get("jwt.secret"); err != nil {
		log.Fatalf("读取 jwt.secret 失败: %v", err)
	} else if ok {
		cfg.JWTSecret = jwtSecret
	}

	pool := sshpool.NewPool(10 * time.Minute)

	if _, _, _, _, err := db.EnsureBootstrapAdmin(d, cfg.BootstrapUser, cfg.BootstrapPass); err != nil {
		log.Fatalf("初始化管理员失败: %v", err)
	}

	schema, err := db.Version(d)
	if err != nil {
		log.Fatalf("读取 schema 版本失败: %v", err)
	}

	// 自更新未注入时按环境变量自建，保证单测/最小启动也能拿到一致的开关语义。
	if wiring == nil {
		wiring = upgradeWiringFromEnv(BuildVersion)
	}
	// 启动对账：上次升级可能停在半途（进程被 systemd 重启），状态文件里的终态
	// 要补写进历史表，否则 App 会永远看到「进行中」。
	if wiring.Manager != nil {
		if snap, ok := wiring.Manager.Reconcile(); ok {
			syncTerminalUpgrade(d, snap)
		}
	}

	stop := make(chan struct{})
	runBackground(d, store, pool, cfg.Key, cfg.PushPlusToken, stop)

	bgStop = stop
	bgDB = d
	bgPool = pool

	return NewRouter(RouterOptions{
		Version:      BuildVersion,
		Schema:       schema,
		DB:           d,
		JWTSecret:    cfg.JWTSecret,
		MasterKey:    cfg.Key,
		Pool:         pool,
		Settings:     store,
		Port:         cfg.Port,
		ComposeRoots: cfg.ComposeRoots,
		WebDir:       os.Getenv("WEB_DIR"),
		Upgrade:      wiring,
	})
}

// StopBackground 优雅停止后台服务并释放连接池 / 数据库（main 在退出信号后调用）。
func StopBackground() {
	if bgStop != nil {
		close(bgStop)
	}
	if bgPool != nil {
		bgPool.CloseAll()
	}
	if bgDB != nil {
		_ = bgDB.Close()
	}
}

// runBackground 启动指标采集 / 告警评估 / 指标清理 / 连接池回收等后台 goroutine，
// 与 main 原有逻辑一致；stop 关闭时各 goroutine 退出。
func runBackground(d *sql.DB, store *settings.Store, pool *sshpool.Pool, masterKey, pushPlusToken string, stop <-chan struct{}) {
	// 连接池回收
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				pool.Reap()
			case <-stop:
				return
			}
		}
	}()

	// 指标采集 + 告警评估
	go func() {
		// 冷却按设置热读一次；后台循环生命周期内不重读，改动间隔需重启生效。
		engine := alert.NewEngine(time.Duration(store.Int("alert.cooldown_minutes", 10)) * time.Minute)
		failCount := make(map[int64]int)
		// 采集改并发后，failCount 与 factsAt 会被多个 goroutine 同时读写。
		var stateMu sync.Mutex
		// 失败只记首次与达到阈值那一次，避免每 30s 刷屏；成功清零后又从 1 开始记。
		noteFail := func(s model.Server, stage string, err error) {
			stateMu.Lock()
			failCount[s.ID]++
			n := failCount[s.ID]
			stateMu.Unlock()
			threshold := store.Int("monitor.offline_threshold", 2)
			if n == 1 || n == threshold {
				log.Printf("指标采集 #%d(%s) %s失败第 %d 次: %v", s.ID, s.Name, stage, n, err)
			}
			if n >= threshold {
				_ = db.UpdateServerStatus(d, s.ID, "offline")
				// 刚跨过阈值时报一次离线告警；此后由引擎冷却负责抑制，
				// 不会每轮失败都重复通知。
				if n == threshold {
					if _, err := engine.EvaluateOffline(d, s.ID, store.GetOr("pushplus.token", pushPlusToken)); err != nil {
						log.Printf("离线告警评估 #%d 失败: %v", s.ID, err)
					}
				}
			}
		}
		// 配置采集的状态：只记「采过没有、上次成没成」。
		//
		// 历史行为是成功后每小时重采一次，但 CPU 型号、内存总量、OS、架构
		// 这些字段根本不会自己变——每台机器每小时多连一次，对 serv00 这类
		// 限制并发/频率的主机是实打实的负担。现在改成：
		//   从未采过 → 采一次；
		//   采成功 → 以后不再自动采（要更新让用户点「刷新配置」）；
		//   采失败 → 5 分钟后重试，直到成功。
		const factsRetryInterval = 5 * time.Minute
		type factsState struct {
			at time.Time
			ok bool
		}
		factsAt := make(map[int64]factsState)
		// 启动预热：库里已有配置的机器视为已采，避免进程重启后全量重采。
		if ids, err := db.ListFactsServerIDs(d); err == nil {
			for _, id := range ids {
				factsAt[id] = factsState{at: time.Now(), ok: true}
			}
		}

		// 单机总预算：建连 + 采样 + 配置采集 + 告警评估。
		const collectTimeout = 20 * time.Second
		// 并发上限。串行时一台不通就吃掉整个周期——3 台不通即拖垮 30s 节奏，
		// 其余机器的采样与告警跟着整体延迟。
		const collectConcurrency = 4

		// collectOne 采集并评估单台；任何失败只影响这一台。
		collectOne := func(s model.Server) {
			cred, err := db.GetDecryptedCredential(d, masterKey, s.ID)
			if err != nil {
				log.Printf("指标采集 #%d(%s) 读取凭据失败: %v", s.ID, s.Name, err)
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), collectTimeout)
			defer cancel()
			cli, err := pool.Get(ctx, s.ID, sshpool.Config{
				Host:        s.Host,
				Port:        s.Port,
				User:        s.SSHUser,
				AuthMethod:  cred.AuthMethod,
				Password:    cred.Password,
				PrivateKey:  cred.PrivateKey,
				KeyPass:     cred.KeyPass,
				SudoElevate: s.SudoElevate,
			})
			if err != nil {
				noteFail(s, "连接", err)
				return
			}

			snap, err := monitor.Collect(ctx, cli)
			if err != nil {
				noteFail(s, "执行采样脚本", err)
				return
			}

			stateMu.Lock()
			failCount[s.ID] = 0
			stateMu.Unlock()
			if err := db.InsertMetric(d, s.ID, snap.CPUPct, snap.MemPct, snap.DiskPct, snap.Load1); err != nil {
				log.Printf("指标采集：写入 #%d 失败: %v", s.ID, err)
			}
			_ = db.UpdateServerStatus(d, s.ID, "online")
			// 恢复在线：复位离线通知状态，下次真离线能立刻再报。
			engine.ClearOffline(s.ID)

			// 静态配置：复用同一连接，只在「没采过」或「上次失败」时补。
			// 失败只记日志，不影响 online 判定——配置采集失败通常是个别命令
			// 缺失（如没有 systemd-detect-virt），不代表主机不可达。
			stateMu.Lock()
			st, seen := factsAt[s.ID]
			stateMu.Unlock()
			needFacts := !seen || (!st.ok && time.Since(st.at) >= factsRetryInterval)
			if needFacts {
				facts, ferr := monitor.CollectFacts(ctx, cli)
				ok := ferr == nil
				if ok {
					facts.ServerID = s.ID
					if uerr := db.UpsertFacts(d, facts); uerr != nil {
						log.Printf("配置采集 #%d(%s) 写入失败: %v", s.ID, s.Name, uerr)
						ok = false
					}
				} else {
					log.Printf("配置采集 #%d(%s) 失败: %v", s.ID, s.Name, ferr)
				}
				stateMu.Lock()
				factsAt[s.ID] = factsState{at: time.Now(), ok: ok}
				stateMu.Unlock()
			}

			hits, err := engine.Evaluate(d, s.ID, &model.ServerMetric{
				CPUPct:  snap.CPUPct,
				MemPct:  snap.MemPct,
				DiskPct: snap.DiskPct,
				Load1:   snap.Load1,
			}, store.GetOr("pushplus.token", pushPlusToken))
			if err != nil {
				log.Printf("告警评估 #%d 失败: %v", s.ID, err)
			} else if hits > 0 {
				log.Printf("告警评估 #%d：命中 %d 条规则", s.ID, hits)
			}
		}

		collect := func() {
			servers, err := db.ListServers(d)
			if err != nil {
				log.Printf("指标采集：列出服务器失败: %v", err)
				return
			}
			var g errgroup.Group
			g.SetLimit(collectConcurrency)
			for _, s := range servers {
				// 「仅保存」的服务器不进轮询：默认 30 秒一次的 SSH 采集会把这些
				// 机器（共享主机、按流量计费、带连接频率限制的）打到限流甚至封端口。
				// 用户手动打开终端 / 文件 / 容器时仍会按需建连。
				if !s.MonitorEnabled {
					continue
				}
				s := s
				g.Go(func() error {
					collectOne(s)
					return nil
				})
			}
			_ = g.Wait()
		}

		collect()
		interval := store.Int("monitor.interval", 30)
		t := time.NewTicker(time.Duration(interval) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				collect()
				if iv := store.Int("monitor.interval", 30); iv != interval {
					interval = iv
					t.Reset(time.Duration(iv) * time.Second)
					log.Printf("采集间隔热更新为 %ds", iv)
				}
			case <-stop:
				return
			}
		}
	}()

	// 指标清理
	go func() {
		prune := func() {
			cutoff := time.Now().AddDate(0, 0, -store.Int("metrics.retention_days", 30))
			n, err := db.PruneMetrics(d, cutoff)
			if err != nil {
				log.Printf("指标清理失败: %v", err)
				return
			}
			if n > 0 {
				log.Printf("指标清理：删除 %d 条早于 %s 的采样", n, cutoff.Format("2006-01-02"))
			}
		}
		prune()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				prune()
			case <-stop:
				return
			}
		}
	}()
}
