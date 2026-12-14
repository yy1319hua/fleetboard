// Package sshpool 负责 SSH 连接池的建立、复用与回收。
package sshpool

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// Config 描述被管机的 SSH 连接参数（凭据为已解密的明文，仅内存中短暂存在）。
type Config struct {
	Host       string
	Port       int
	User       string
	AuthMethod string // password | key
	Password   string
	PrivateKey string
	KeyPass    string
	// SudoElevate 为 true 时，该连接上的远端命令以 `sudo -n`（免密 sudo）执行。
	SudoElevate bool
}

func (c Config) port() int {
	if c.Port == 0 {
		return 22
	}
	return c.Port
}

func (c Config) user() string {
	if c.User == "" {
		return "root"
	}
	return c.User
}

func (c Config) addr() string {
	return net.JoinHostPort(c.Host, fmt.Sprintf("%d", c.port()))
}

// authMethods 构造 ssh.AuthMethod 列表。
func (c Config) authMethods() ([]ssh.AuthMethod, error) {
	switch c.AuthMethod {
	case "password":
		if c.Password == "" {
			return nil, errors.New("认证方式为 password 但密码为空")
		}
		return passwordAuthMethods(c.Password), nil
	case "", "key":
		if c.PrivateKey == "" {
			return nil, errors.New("认证方式为 key 但私钥为空")
		}
		var (
			signer ssh.Signer
			err    error
		)
		if c.KeyPass != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(c.PrivateKey), []byte(c.KeyPass))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(c.PrivateKey))
		}
		if err != nil {
			return nil, fmt.Errorf("解析私钥失败: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		return nil, fmt.Errorf("未知认证方式: %q", c.AuthMethod)
	}
}

// passwordAuthMethods 返回密码登录用的认证方法。
//
// 只给 ssh.Password 是不够的：开放 SSH 的发行版默认把 PasswordAuthentication
// 关掉、只留 ChallengeResponseAuthentication（即 keyboard-interactive），
// 共享主机（serv00 之类）也常见这种配置。这类服务器对 `password` 方法直接
// 回 `no supported methods remain`，而 OpenSSH 客户端能连上——因为它在
// 服务器只提供 keyboard-interactive 时会自动走那条路，交互提示里再收密码。
//
// 两种方法都提供，服务器提供哪种就走哪种；顺序上先试 password，避免对
// 支持两种方法的机器多做一轮交互。
func passwordAuthMethods(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(password),
		ssh.KeyboardInteractive(keyboardPassword(password)),
	}
}

// keyboardPassword 构造 keyboard-interactive 的应答逻辑。
//
// **只回答密码**：其它提问（短信/OTP 验证码、二次确认、yes/no）一律留空，
// 让服务器按自己的流程处理。把所有提问都填上密码，会让验证码错误、账号被
// 风控锁定，且把一个秘密送到与它无关的提示上。
//
// 判断依据是「不回显」+ 提示语像密码；只有一个提问时不看措辞直接当密码
// （各发行版 / PAM 模块的提示语差异太大，按措辞匹配会漏掉一批机器）。
func keyboardPassword(password string) ssh.KeyboardInteractiveChallenge {
	return func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i, q := range questions {
			hidden := i >= len(echos) || !echos[i]
			if !hidden {
				continue
			}
			if len(questions) == 1 || isPasswordPrompt(q) {
				answers[i] = password
			}
		}
		return answers, nil
	}
}

// isPasswordPrompt 判断提示语是否在要登录密码。
func isPasswordPrompt(q string) bool {
	low := strings.ToLower(q)
	return strings.Contains(low, "password") ||
		strings.Contains(low, "passcode") ||
		strings.Contains(q, "密码")
}

// Dialer 抽象底层建连，便于测试注入。
type Dialer func(ctx context.Context, cfg Config) (*ssh.Client, error)

// DefaultDialer 使用标准 SSH 协议建连。
func DefaultDialer(ctx context.Context, cfg Config) (*ssh.Client, error) {
	auths, err := cfg.authMethods()
	if err != nil {
		return nil, err
	}

	cc := &ssh.ClientConfig{
		User: cfg.user(),
		Auth: auths,
		// 首次信任（TOFU）；后续可切换为 known_hosts 校验。
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		// 注意：ClientConfig.Timeout 只被 ssh.Dial 使用，对下面手工建的 conn 无效，
		// 真正的握手上限由 SetDeadline 控制（见 handshakeTimeout）。
		Timeout: 10 * time.Second,
	}

	d := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", cfg.addr())
	if err != nil {
		return nil, err
	}

	// 握手必须有上限：ssh.NewClientConn 会一直等对端的 version 字符串，
	// 且 ClientConfig.Timeout 只对 ssh.Dial 生效、对这条已建好的 conn 无效。
	// 部分主机（如限制并发连接的虚拟主机）收下 TCP 后不回 banner，此时
	// 没有 deadline 就会永久阻塞——拨号协程泄漏、socket 半死挂在 ESTAB。
	deadline := time.Now().Add(handshakeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl // 调用方给得更紧时以调用方为准
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, cfg.addr(), cc)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH 握手未完成（对端无响应或拒绝并发连接）: %w", err)
	}
	// 握手完成后清掉 deadline：这条 conn 之后承载终端、SFTP 等长连接，
	// 残留 deadline 会让所有读写到点统一超时。
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sc.Close()
		_ = conn.Close()
		return nil, err
	}
	return ssh.NewClient(sc, chans, reqs), nil
}

// handshakeTimeout 是 TCP 建连后完成 SSH 握手的上限。
//
// 10s 与拨号超时一致：超过这个时间对端仍未完成密钥交换，基本可判为
// 不可用（虚拟主机限制并发连接时表现为「收下连接后不回话」）。
const handshakeTimeout = 10 * time.Second

type entry struct {
	client   *ssh.Client
	lastUsed time.Time
}

// dialCall 是一次进行中的建连，供并发 Get 的其它 goroutine 等待复用。
type dialCall struct {
	done chan struct{}
	err  error
}

// Pool 按 serverID 复用 SSH 长连接，并惰性/周期标记空闲连接。
type Pool struct {
	mu      sync.Mutex
	entries map[int64]*entry
	dialing map[int64]*dialCall
	idleTTL time.Duration
	dial    Dialer
	aliveFn func(*ssh.Client) bool
	now     func() time.Time
}

// NewPool 创建连接池；idleTTL 为空闲连接保留时长。
func NewPool(idleTTL time.Duration) *Pool {
	p := &Pool{
		entries: make(map[int64]*entry),
		dialing: make(map[int64]*dialCall),
		idleTTL: idleTTL,
		dial:    DefaultDialer,
		now:     time.Now,
	}
	p.aliveFn = p.probeAlive
	return p
}

// SetDialer 替换底层建连函数（测试用）。
func (p *Pool) SetDialer(d Dialer) { p.dial = d }

// Get 返回指定服务器可用的连接；已有连接失活则重建。
//
// 两条硬约束：
//  1. 持锁期间绝不建连、绝不做存活探测——一次最长 10s 的建连或 5s 的
//     keepalive 会让其它所有机器的请求排队等同一把锁，表现为「一台机器
//     不健康、整个面板卡住、所有机器一起掉线」。
//  2. 同一 serverID 的并发 Get 只建一条连接（singleflight），其余等待复用。
func (p *Pool) Get(ctx context.Context, serverID int64, cfg Config) (*ssh.Client, error) {
	cli, err := p.get(ctx, serverID, cfg)
	if err != nil {
		return nil, err
	}
	if cli == nil {
		// 拨号器返回 (nil, nil) 是调用方的实现错误。放行会让上层在 nil 上
		// panic，最终变成 500 + 空响应体——比在这里明确报错难查得多。
		return nil, errors.New("拨号返回了空连接")
	}
	SetElevated(cli, cfg.SudoElevate)
	return cli, nil
}

func (p *Pool) get(ctx context.Context, serverID int64, cfg Config) (*ssh.Client, error) {
	if cli, ok := p.reusable(serverID); ok {
		return cli, nil
	}
	return p.dialOnce(ctx, serverID, cfg)
}

// reusable 取出池中可用连接。锁内只做取指针与刷新 lastUsed，探测在锁外。
func (p *Pool) reusable(serverID int64) (*ssh.Client, bool) {
	p.mu.Lock()
	e, ok := p.entries[serverID]
	if !ok {
		p.mu.Unlock()
		return nil, false
	}
	cli := e.client
	e.lastUsed = p.now()
	p.mu.Unlock()

	if p.aliveFn(cli) {
		return cli, true
	}
	p.invalidate(serverID, cli)
	return nil, false
}

// invalidate 移除并关闭一条已判定失活的连接；只在条目仍是这条连接时动手。
func (p *Pool) invalidate(serverID int64, cli *ssh.Client) {
	p.mu.Lock()
	if e, ok := p.entries[serverID]; ok && e.client == cli {
		delete(p.entries, serverID)
	}
	p.mu.Unlock()
	forgetElevated(cli)
	_ = cli.Close()
}

// dialOnce 建连并把结果放进池；同一 serverID 并发时只有一个真正的拨号者。
func (p *Pool) dialOnce(ctx context.Context, serverID int64, cfg Config) (*ssh.Client, error) {
	p.mu.Lock()
	if call, ok := p.dialing[serverID]; ok {
		p.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			if cli, ok := p.reusable(serverID); ok {
				return cli, nil
			}
			return nil, errors.New("sshpool: 连接建立后不可用")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &dialCall{done: make(chan struct{})}
	p.dialing[serverID] = call
	p.mu.Unlock()

	cli, err := p.dial(ctx, cfg) // 锁外拨号，慢的只是这一台

	p.mu.Lock()
	delete(p.dialing, serverID)
	if err == nil {
		p.entries[serverID] = &entry{client: cli, lastUsed: p.now()}
	}
	call.err = err
	p.mu.Unlock()
	close(call.done)

	if err != nil {
		return nil, err
	}
	return cli, nil
}

// Probe 用给定配置拨一次 SSH，成功即刻关闭并返回耗时；**不入池、不缓存**。
//
// 连接预检在没有 serverID 时调用：既没有可复用的连接，也不该为一次性的
// 试探在池子里占一个槽位（否则试探失败还会留下半死条目）。
func (p *Pool) Probe(ctx context.Context, cfg Config) (time.Duration, error) {
	start := p.now()
	c, err := p.dial(ctx, cfg)
	elapsed := p.now().Sub(start)
	if err != nil {
		return elapsed, err
	}
	if c != nil {
		_ = c.Close()
	}
	return elapsed, nil
}

// Close 关闭并移除指定服务器的连接。
func (p *Pool) Close(serverID int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.entries[serverID]; ok {
		forgetElevated(e.client)
		_ = e.client.Close()
		delete(p.entries, serverID)
	}
}

// CloseAll 关闭全部连接。
func (p *Pool) CloseAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, e := range p.entries {
		forgetElevated(e.client)
		_ = e.client.Close()
		delete(p.entries, id)
	}
}

// reapProbeConcurrency 限制一轮探活的并发数。
//
// 探活是网络往返，几十台机器同时发会瞬时打出一批 SSH 请求；限到 4 路既能把
// 一轮的总耗时压在可接受范围（最坏 ceil(n/4)×5s），又不会形成突发。
const reapProbeConcurrency = 4

// Reap 回收空闲连接——但只在**确认它已经死了**的时候关闭。
//
// 为什么不能按 lastUsed 直接关：池里没有「会话是否在途」的信息，而 apt 全量
// 升级、docker logs -f、大文件传输可能持续十几分钟以上，仅凭空闲时间关闭会把
// 这些任务静默腰斩（任务中断且不留明确报错）。
//
// 为什么也不能只标记不关：标记后的连接要等到下一轮 Get 才被处理，长期不访问
// 的机器就会一直占着半死的 socket 和它的读写 goroutine。
//
// 所以判断依据换成「连接还活着吗」：
//   - 探活成功 → 连接健康，保留（顺带刷新 lastUsed，下一轮 TTL 后再看）；
//   - 探活失败 → 连接已死，关闭并从池中移除，下次访问重建。
//
// 这样长任务永远不会被回收动作打断——活着的连接一律不动；死连接也不会滞留。
func (p *Pool) Reap() int {
	type candidate struct {
		id  int64
		cli *ssh.Client
	}

	p.mu.Lock()
	now := p.now()
	cutoff := now.Add(-p.idleTTL)
	cands := make([]candidate, 0, len(p.entries))
	for id, e := range p.entries {
		if !e.lastUsed.Before(cutoff) {
			continue
		}
		// 本轮已经看过它了：先刷新时间戳，避免探活耗时导致下一轮立刻重复探测。
		e.lastUsed = now
		cands = append(cands, candidate{id: id, cli: e.client})
	}
	p.mu.Unlock()

	if len(cands) == 0 {
		return 0
	}

	var closed atomic.Int32
	var wg sync.WaitGroup
	sem := make(chan struct{}, reapProbeConcurrency)
	for _, c := range cands {
		wg.Add(1)
		go func(c candidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if p.aliveFn(c.cli) {
				return
			}
			// invalidate 内部会校验「池里的条目仍是这条连接」，避免误删刚被
			// 其它 goroutine 重建的新连接。
			p.invalidate(c.id, c.cli)
			closed.Add(1)
		}(c)
	}
	wg.Wait()
	return int(closed.Load())
}

// Len 返回当前缓存的连接数。
func (p *Pool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// keepAliveTimeout 是存活探测的上限。
//
// SendRequest 是同步阻塞的：连接被 NAT/Tailscale 静默丢弃（TCP 半开）时，
// 它会一直等到内核重传超时（可达数分钟）。探测必须在池锁之外做，否则一次
// 卡住会让所有机器的请求一起排队——表现为「面板卡住、所有机器一起掉线」。
// 超时即判定连接不可用并主动关闭，让下次调用重建。
const keepAliveTimeout = 5 * time.Second

func (p *Pool) probeAlive(c *ssh.Client) bool {
	if c == nil {
		return false
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		// ok=false（服务端不支持该请求）仍算存活，只看传输层错误
		return err == nil
	case <-time.After(keepAliveTimeout):
		_ = c.Close()
		return false
	}
}
