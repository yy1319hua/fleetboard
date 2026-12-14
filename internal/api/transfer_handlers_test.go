package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/yy1319hua/fleetboard/internal/file"
)

func TestCreateTransferValidation(t *testing.T) {
	r, d := newAuthTestServer(t)
	defer d.Close()
	tokens := loginTokens(t, r)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"same server", map[string]any{
			"from_server_id": 1, "from_path": "/a", "to_server_id": 1, "to_path": "/b",
		}, http.StatusBadRequest},
		{"bad from path", map[string]any{
			"from_server_id": 1, "from_path": "relative", "to_server_id": 2, "to_path": "/b",
		}, http.StatusBadRequest},
		{"bad to path", map[string]any{
			"from_server_id": 1, "from_path": "/a", "to_server_id": 2, "to_path": "/../b",
		}, http.StatusBadRequest},
		{"root target", map[string]any{
			"from_server_id": 1, "from_path": "/a", "to_server_id": 2, "to_path": "/",
		}, http.StatusBadRequest},
		{"missing server", map[string]any{
			"from_server_id": 999, "from_path": "/a", "to_server_id": 2, "to_path": "/b",
		}, http.StatusNotFound},
	}
	for _, tc := range cases {
		w := authReq(r, http.MethodPost, "/api/files/transfer", tokens.AccessToken, tc.body)
		if w.Code != tc.want {
			t.Errorf("%s: status=%d, want %d, body=%s", tc.name, w.Code, tc.want, w.Body)
		}
	}
}

func TestTransferJobNotFound(t *testing.T) {
	r, d := newAuthTestServer(t)
	defer d.Close()
	tokens := loginTokens(t, r)

	w := authReq(r, http.MethodGet, "/api/files/transfer/nope", tokens.AccessToken, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("GET status=%d, want 404", w.Code)
	}
	w = authReq(r, http.MethodPost, "/api/files/transfer/nope/cancel", tokens.AccessToken, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("cancel status=%d, want 404", w.Code)
	}
}

func TestTransferRequiresAuth(t *testing.T) {
	r, d := newAuthTestServer(t)
	defer d.Close()

	w := authReq(r, http.MethodPost, "/api/files/transfer", "", map[string]any{})
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status=%d, want 401", w.Code)
	}
}

// TestTransferManagerSerialQueue 验证全局同一时刻只跑一个任务，且按提交顺序执行。
func TestTransferManagerSerialQueue(t *testing.T) {
	m := newTransferManager(nil, "", nil)

	var (
		inFlight int32
		maxSeen  int32
		order    []int64
		mu       sync.Mutex
	)
	m.open = func(ctx context.Context, serverID int64) (*sftp.Client, error) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			old := atomic.LoadInt32(&maxSeen)
			if cur <= old || atomic.CompareAndSwapInt32(&maxSeen, old, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		order = append(order, serverID)
		mu.Unlock()
		atomic.AddInt32(&inFlight, -1)
		return nil, errors.New("fake dial fail")
	}

	makeJob := func(id string, from int64) *transferJob {
		ctx, cancel := context.WithCancel(context.Background())
		return &transferJob{
			ID: id, FromServerID: from, FromPath: "/a", ToServerID: 99, ToPath: "/b",
			Plan: &file.TransferPlan{FromRoot: "/a", ToRoot: "/b"}, status: transferQueued,
			createdAt: time.Now(), updatedAt: time.Now(), ctx: ctx, cancel: cancel,
		}
	}

	// 一次性入队，避免 worker 已经结束又重启造成假并发。
	m.mu.Lock()
	m.workerOn = true
	for i := 0; i < 5; i++ {
		j := makeJob(string(rune('a'+i)), int64(i+1))
		m.jobs[j.ID] = j
		m.queue = append(m.queue, j)
	}
	m.mu.Unlock()
	m.worker()

	if atomic.LoadInt32(&maxSeen) != 1 {
		t.Errorf("并发峰值=%d，应为 1（全局串行）", maxSeen)
	}
	if len(order) != 5 {
		t.Fatalf("执行次数=%d, want 5", len(order))
	}
	for i, id := range order {
		if id != int64(i+1) {
			t.Errorf("执行顺序不符：第 %d 个是 %d", i, id)
		}
	}
	for _, j := range m.jobs {
		if j.snapshot().Status != transferFailed {
			t.Errorf("任务 %s 状态=%s，期望 failed", j.ID, j.snapshot().Status)
		}
	}
}

// TestTransferCancelQueued 验证排队中的任务被取消后不会被执行。
func TestTransferCancelQueued(t *testing.T) {
	m := newTransferManager(nil, "", nil)
	m.open = func(ctx context.Context, serverID int64) (*sftp.Client, error) {
		if serverID == 1 {
			time.Sleep(20 * time.Millisecond)
		}
		return nil, errors.New("fake dial fail")
	}

	newJob := func(id string, from int64) *transferJob {
		ctx, cancel := context.WithCancel(context.Background())
		return &transferJob{
			ID: id, FromServerID: from, FromPath: "/a", ToServerID: 99, ToPath: "/b",
			Plan: &file.TransferPlan{FromRoot: "/a", ToRoot: "/b"}, status: transferQueued,
			createdAt: time.Now(), updatedAt: time.Now(), ctx: ctx, cancel: cancel,
		}
	}
	j1 := newJob("j1", 1)
	j2 := newJob("j2", 2)
	m.mu.Lock()
	m.workerOn = true
	m.jobs[j1.ID] = j1
	m.jobs[j2.ID] = j2
	m.queue = append(m.queue, j1, j2)
	m.mu.Unlock()

	go m.worker()
	time.Sleep(5 * time.Millisecond) // 让 j1 进入执行、j2 仍在排队
	j2.cancelJob()
	time.Sleep(60 * time.Millisecond) // 等 worker 结束

	if got := j2.snapshot().Status; got != transferCanceled {
		t.Errorf("j2 状态=%s，期望 %s", got, transferCanceled)
	}
	if got := j1.snapshot().Status; got != transferFailed {
		t.Errorf("j1 状态=%s，期望 %s", got, transferFailed)
	}
}
