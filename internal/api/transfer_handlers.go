package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"github.com/yy1319hua/fleetboard/internal/file"
	"github.com/yy1319hua/fleetboard/internal/sshpool"
)

// 跨机复制（面板中转）任务状态。
const (
	transferQueued   = "queued"
	transferRunning  = "running"
	transferDone     = "done"
	transferFailed   = "failed"
	transferCanceled = "cancelled"
)

// transferJob 是一次跨机复制任务。
//
// 全局串行：同一时刻只跑一个任务，其余按提交顺序排队。
// 任务只存在内存里（面板重启即丢），进度/结果通过 GET 轮询。
type transferJob struct {
	ID           string
	FromServerID int64
	FromPath     string
	ToServerID   int64
	ToPath       string
	Overwrite    bool
	Plan         *file.TransferPlan

	mu          sync.Mutex
	status      string
	copiedBytes int64
	filesDone   int
	currentPath string
	errMsg      string
	createdAt   time.Time
	updatedAt   time.Time
	ctx         context.Context
	cancel      context.CancelFunc
	src         *sftp.Client
	dst         *sftp.Client
}

// transferJobView 是任务对外的 JSON 视图。
type transferJobView struct {
	JobID        string    `json:"job_id"`
	Status       string    `json:"status"`
	FromServerID int64     `json:"from_server_id"`
	FromPath     string    `json:"from_path"`
	ToServerID   int64     `json:"to_server_id"`
	ToPath       string    `json:"to_path"`
	Overwrite    bool      `json:"overwrite"`
	TotalBytes   int64     `json:"total_bytes"`
	CopiedBytes  int64     `json:"copied_bytes"`
	FilesTotal   int       `json:"files_total"`
	FilesDone    int       `json:"files_done"`
	CurrentPath  string    `json:"current_path"`
	Skipped      []string  `json:"skipped"`
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (j *transferJob) snapshot() transferJobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	skipped := make([]string, 0, len(j.Plan.Skipped))
	skipped = append(skipped, j.Plan.Skipped...)
	return transferJobView{
		JobID:        j.ID,
		Status:       j.status,
		FromServerID: j.FromServerID,
		FromPath:     j.FromPath,
		ToServerID:   j.ToServerID,
		ToPath:       j.ToPath,
		Overwrite:    j.Overwrite,
		TotalBytes:   j.Plan.TotalBytes,
		CopiedBytes:  j.copiedBytes,
		FilesTotal:   len(j.Plan.Files),
		FilesDone:    j.filesDone,
		CurrentPath:  j.currentPath,
		Skipped:      skipped,
		Error:        j.errMsg,
		CreatedAt:    j.createdAt,
		UpdatedAt:    j.updatedAt,
	}
}

func (j *transferJob) setClients(src, dst *sftp.Client) {
	j.mu.Lock()
	j.src, j.dst = src, dst
	canceled := j.status == transferCanceled
	j.mu.Unlock()
	if canceled {
		if src != nil {
			_ = src.Close()
		}
		if dst != nil {
			_ = dst.Close()
		}
	}
}

// cancelJob 取消任务：置为 cancelled，让 ctx 结束，并关闭在用的 SFTP 会话
// 以打断可能阻塞在网络读上的调用。
func (j *transferJob) cancelJob() {
	j.mu.Lock()
	if j.status == transferQueued || j.status == transferRunning {
		j.status = transferCanceled
		j.updatedAt = time.Now()
		if j.ctx != nil && j.cancel != nil {
			j.cancel()
		}
		if j.src != nil {
			_ = j.src.Close()
		}
		if j.dst != nil {
			_ = j.dst.Close()
		}
	}
	j.mu.Unlock()
}

// transferManager 管理任务队列与执行（全局并发 1）。
type transferManager struct {
	db        *sql.DB
	masterKey string
	pool      *sshpool.Pool
	open      func(ctx context.Context, serverID int64) (*sftp.Client, error)

	mu       sync.Mutex
	jobs     map[string]*transferJob
	queue    []*transferJob
	workerOn bool
	ttl      time.Duration
}

func newTransferManager(d *sql.DB, masterKey string, pool *sshpool.Pool) *transferManager {
	m := &transferManager{
		db:        d,
		masterKey: masterKey,
		pool:      pool,
		jobs:      make(map[string]*transferJob),
		ttl:       time.Hour,
	}
	m.open = func(ctx context.Context, serverID int64) (*sftp.Client, error) {
		return openSFTPCtx(ctx, m.db, m.masterKey, m.pool, serverID)
	}
	return m
}

func (m *transferManager) enqueue(j *transferJob) {
	m.mu.Lock()
	m.pruneLocked()
	m.jobs[j.ID] = j
	m.queue = append(m.queue, j)
	if !m.workerOn {
		m.workerOn = true
		go m.worker()
	}
	m.mu.Unlock()
}

// pruneLocked 清理超过 TTL 的已终态任务（只在 enqueue 时触发，避免额外 goroutine）。
func (m *transferManager) pruneLocked() {
	cutoff := time.Now().Add(-m.ttl)
	for id, j := range m.jobs {
		j.mu.Lock()
		old := j.status != transferQueued && j.status != transferRunning && j.updatedAt.Before(cutoff)
		j.mu.Unlock()
		if old {
			delete(m.jobs, id)
		}
	}
}

func (m *transferManager) get(id string) *transferJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]
}

func (m *transferManager) worker() {
	for {
		m.mu.Lock()
		if len(m.queue) == 0 {
			m.workerOn = false
			m.mu.Unlock()
			return
		}
		j := m.queue[0]
		m.queue = m.queue[1:]
		m.mu.Unlock()

		m.runJob(j)
	}
}

func (m *transferManager) runJob(j *transferJob) {
	j.mu.Lock()
	if j.status != transferQueued {
		j.mu.Unlock()
		return
	}
	j.status = transferRunning
	j.updatedAt = time.Now()
	ctx := j.ctx
	j.mu.Unlock()

	finishWith := func(status, msg string) {
		j.mu.Lock()
		if j.status == transferRunning {
			j.status = status
			j.errMsg = msg
			j.updatedAt = time.Now()
		}
		j.mu.Unlock()
	}

	src, err := m.open(ctx, j.FromServerID)
	if err != nil {
		finishWith(transferFailed, "A 机连接失败："+err.Error())
		return
	}
	defer func() { _ = src.Close() }()
	if ctx.Err() != nil {
		finishWith(transferCanceled, "")
		return
	}
	dst, err := m.open(ctx, j.ToServerID)
	if err != nil {
		finishWith(transferFailed, "B 机连接失败："+err.Error())
		return
	}
	defer func() { _ = dst.Close() }()

	j.setClients(src, dst)
	defer j.setClients(nil, nil)

	// 扫描与真正开始复制之间目标可能被改动，执行前再确认一次。
	if err := file.CheckTransferTarget(dst, j.Plan, j.Overwrite); err != nil {
		if errors.Is(err, file.ErrTransferTargetExists) {
			finishWith(transferFailed, "目标路径已存在且未确认覆盖："+j.ToPath)
		} else {
			finishWith(transferFailed, "检查目标路径失败："+err.Error())
		}
		return
	}

	err = file.ExecuteTransfer(ctx, src, dst, j.Plan, j.Overwrite, func(p file.TransferProgress) {
		j.mu.Lock()
		j.copiedBytes = p.CopiedBytes
		j.filesDone = p.FilesDone
		j.currentPath = p.CurrentPath
		j.updatedAt = time.Now()
		j.mu.Unlock()
	})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			finishWith(transferCanceled, "")
		} else {
			finishWith(transferFailed, err.Error())
		}
		return
	}

	j.mu.Lock()
	if j.status == transferRunning {
		j.status = transferDone
		j.copiedBytes = j.Plan.TotalBytes
		j.filesDone = len(j.Plan.Files)
		j.currentPath = ""
		j.updatedAt = time.Now()
	}
	j.mu.Unlock()
}

// transferRequest 是 POST /api/files/transfer 的请求体。
type transferRequest struct {
	FromServerID int64  `json:"from_server_id"`
	FromPath     string `json:"from_path"`
	ToServerID   int64  `json:"to_server_id"`
	ToPath       string `json:"to_path"`
	Overwrite    bool   `json:"overwrite"`
}

// createTransferHandler 创建跨机复制任务。
//
// POST /api/files/transfer
//
// 同步阶段完成：参数校验、扫描源（大小上限）、检查目标是否已存在。
//   - 源超限 → 400，并提示改用其它方式；
//   - 目标已存在且未带 overwrite=true → 409（前端据此弹覆盖确认框）；
//   - 其余校验通过 → 202 + 任务视图，后台串行执行。
func createTransferHandler(m *transferManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req transferRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, ErrBadRequest(`请求体需为 {"from_server_id":1,"from_path":"/a","to_server_id":2,"to_path":"/b","overwrite":false}`))
			return
		}
		if req.FromServerID <= 0 || req.ToServerID <= 0 {
			Fail(c, ErrBadRequest("from_server_id / to_server_id 非法"))
			return
		}
		if req.FromServerID == req.ToServerID {
			Fail(c, ErrBadRequest("源服务器与目标服务器不能相同（同机复制请用文件管理的复制功能）"))
			return
		}
		if err := file.ValidatePath(req.FromPath); err != nil {
			Fail(c, ErrBadRequest("源路径"+err.Error()))
			return
		}
		if err := file.ValidatePath(req.ToPath); err != nil {
			Fail(c, ErrBadRequest("目标路径"+err.Error()))
			return
		}
		if path.Base(req.ToPath) == "/" || path.Base(req.ToPath) == "." {
			Fail(c, ErrBadRequest("目标路径不能是根目录"))
			return
		}

		scanCtx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
		defer cancel()

		src, err := openSFTPCtx(scanCtx, m.db, m.masterKey, m.pool, req.FromServerID)
		if err != nil {
			Fail(c, err)
			return
		}
		plan, err := file.ScanTransfer(scanCtx, src, req.FromPath)
		_ = src.Close()
		if err != nil {
			var tooLarge *file.TransferTooLargeError
			if errors.As(err, &tooLarge) {
				Fail(c, ErrBadRequest(tooLarge.Error()))
				return
			}
			Fail(c, fileErr("读取源路径", err))
			return
		}
		plan.ToRoot = req.ToPath

		dst, err := openSFTPCtx(scanCtx, m.db, m.masterKey, m.pool, req.ToServerID)
		if err != nil {
			Fail(c, err)
			return
		}
		checkErr := file.CheckTransferTarget(dst, plan, req.Overwrite)
		_ = dst.Close()
		if checkErr != nil {
			if errors.Is(checkErr, file.ErrTransferTargetExists) {
				Fail(c, ErrConflict("目标路径已存在："+req.ToPath))
				return
			}
			Fail(c, ErrBadRequest("检查目标路径失败："+checkErr.Error()))
			return
		}

		ctx, cancelJob := context.WithCancel(context.Background())
		now := time.Now()
		j := &transferJob{
			ID:           uuid.NewString(),
			FromServerID: req.FromServerID,
			FromPath:     req.FromPath,
			ToServerID:   req.ToServerID,
			ToPath:       req.ToPath,
			Overwrite:    req.Overwrite,
			Plan:         plan,
			status:       transferQueued,
			createdAt:    now,
			updatedAt:    now,
			ctx:          ctx,
			cancel:       cancelJob,
		}
		m.enqueue(j)

		c.Header("Location", "/api/files/transfer/"+j.ID)
		c.JSON(http.StatusAccepted, Response{Code: CodeOK, Msg: "ok", Data: j.snapshot()})
	}
}

// getTransferHandler 查询任务进度。
// GET /api/files/transfer/:job_id
func getTransferHandler(m *transferManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		j := m.get(c.Param("job_id"))
		if j == nil {
			Fail(c, ErrNotFound("任务不存在或已过期"))
			return
		}
		OK(c, j.snapshot())
	}
}

// cancelTransferHandler 取消任务（排队中的直接标记取消，运行中的中断并清理临时文件）。
// POST /api/files/transfer/:job_id/cancel
func cancelTransferHandler(m *transferManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		j := m.get(c.Param("job_id"))
		if j == nil {
			Fail(c, ErrNotFound("任务不存在或已过期"))
			return
		}
		j.cancelJob()
		OK(c, j.snapshot())
	}
}
