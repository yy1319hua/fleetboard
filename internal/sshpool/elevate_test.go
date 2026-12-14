package sshpool

import (
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestElevateMarkers(t *testing.T) {
	var cli ssh.Client
	if Elevated(&cli) {
		t.Fatal("新连接默认不应提权")
	}

	SetElevated(&cli, true)
	if !Elevated(&cli) {
		t.Fatal("SetElevated(true) 后应为提权")
	}

	// PrepareScriptFor：普通连接走 /bin/sh，提权连接走 sudo -n /bin/sh。
	var s1, s2 ssh.Session
	if got := PrepareScriptFor(&ssh.Client{}, &s1, "id"); got != ShPath {
		t.Errorf("未提权命令=%q, want %q", got, ShPath)
	}
	if got := PrepareScriptFor(&cli, &s2, "id"); got != "sudo -n "+ShPath {
		t.Errorf("提权命令=%q, want %q", got, "sudo -n "+ShPath)
	}

	SetElevated(&cli, false)
	if Elevated(&cli) {
		t.Fatal("SetElevated(false) 后不应再是提权")
	}
}
