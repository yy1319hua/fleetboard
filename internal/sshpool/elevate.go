package sshpool

import (
	"sync"

	"golang.org/x/crypto/ssh"
)

// elevatedClients 记录哪些 SSH 连接开启了 sudo 提权。
//
// 为什么挂在连接对象上而不是每个调用方自己记：连接池按 serverID 复用连接，
// 同一条连接会被文件、容器、监控、日志等多个入口同时使用。把开关记在
// *ssh.Client 上，所有执行点只需问一句 Elevated(cli) 即可，不会出现
// 「容器页记得提权、日志流忘了」这类漏改。
var elevatedClients sync.Map

// SetElevated 设置某条连接是否启用 sudo 提权（每次 Pool.Get 都会按最新配置刷新）。
func SetElevated(cli *ssh.Client, on bool) {
	if cli == nil {
		return
	}
	if on {
		elevatedClients.Store(cli, struct{}{})
	} else {
		elevatedClients.Delete(cli)
	}
}

// Elevated 查询某条连接是否启用 sudo 提权；nil 或未登记一律 false。
func Elevated(cli *ssh.Client) bool {
	if cli == nil {
		return false
	}
	_, ok := elevatedClients.Load(cli)
	return ok
}

func forgetElevated(cli *ssh.Client) {
	if cli != nil {
		elevatedClients.Delete(cli)
	}
}
