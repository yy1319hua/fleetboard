package db

import (
	"errors"
	"testing"
)

const testMasterKey = "test-master-key"

func TestCreateServerStoresEncrypted(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{
		Name:       "vps1",
		Host:       "1.2.3.4",
		AuthMethod: "key",
		PrivateKey: "PRIVATE-KEY-CONTENT",
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if s.ID == 0 || s.Name != "vps1" {
		t.Errorf("server=%+v", s)
	}

	// 直接查库：落库必须是密文
	var keyEnc string
	if err := d.QueryRow(`SELECT key_enc FROM ssh_credentials WHERE server_id = ?`, s.ID).Scan(&keyEnc); err != nil {
		t.Fatal(err)
	}
	if keyEnc == "" || keyEnc == "PRIVATE-KEY-CONTENT" {
		t.Fatalf("私钥未加密存储: %q", keyEnc)
	}

	c, err := GetDecryptedCredential(d, testMasterKey, s.ID)
	if err != nil {
		t.Fatalf("GetDecryptedCredential: %v", err)
	}
	if c.PrivateKey != "PRIVATE-KEY-CONTENT" {
		t.Errorf("解密私钥=%q", c.PrivateKey)
	}
	if c.AuthMethod != "key" {
		t.Errorf("auth_method=%q", c.AuthMethod)
	}
}

func TestCreateServerDefaults(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{Name: "h", Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Port != 22 {
		t.Errorf("port=%d, want 22", s.Port)
	}
	if s.SSHUser != "root" {
		t.Errorf("ssh_user=%q, want root", s.SSHUser)
	}
	if s.AuthMethod != "key" {
		t.Errorf("auth_method=%q, want key", s.AuthMethod)
	}
}

func TestCreateServerRequiresNameHost(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	if _, err := CreateServer(d, testMasterKey, CreateServerInput{}); err == nil {
		t.Error("缺名称/主机应报错")
	}
}

func TestListAndGetServer(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s1, err := CreateServer(d, testMasterKey, CreateServerInput{Name: "a", Host: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateServer(d, testMasterKey, CreateServerInput{Name: "b", Host: "b"}); err != nil {
		t.Fatal(err)
	}

	list, err := ListServers(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Errorf("len=%d, want 2", len(list))
	}

	got, err := GetServer(d, s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "a" {
		t.Errorf("name=%q", got.Name)
	}
}

func TestGetServerNotFound(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	if _, err := GetServer(d, 999); !errors.Is(err, ErrServerNotFound) {
		t.Errorf("err=%v, want ErrServerNotFound", err)
	}
}

func TestDeleteServerCascades(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{Name: "x", Host: "x", PrivateKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	// 从表大多在建表时没有声明外键，删服务器必须由 DeleteServer 显式清理。
	if _, err := d.Exec(`INSERT INTO server_metrics (server_id, cpu_pct) VALUES (?, 1)`, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO alert_rules (server_id, metric) VALUES (?, 'cpu_pct')`, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO alert_events (server_id, title) VALUES (?, 't')`, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO server_facts (server_id) VALUES (?)`, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO file_cache (server_id, path) VALUES (?, '/')`, s.ID); err != nil {
		t.Fatal(err)
	}

	if err := DeleteServer(d, s.ID); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	if _, err := GetServer(d, s.ID); !errors.Is(err, ErrServerNotFound) {
		t.Errorf("删除后应查不到: %v", err)
	}

	for _, tbl := range []string{
		"ssh_credentials", "server_facts", "server_metrics",
		"alert_rules", "alert_events", "file_cache",
	} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(1) FROM `+tbl+` WHERE server_id = ?`, s.ID).Scan(&n); err != nil {
			t.Fatalf("%s 计数: %v", tbl, err)
		}
		if n != 0 {
			t.Errorf("%s 未随服务器删除清理: n=%d", tbl, n)
		}
	}
}

func TestDeleteServerNotFound(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	if err := DeleteServer(d, 12345); !errors.Is(err, ErrServerNotFound) {
		t.Errorf("err=%v, want ErrServerNotFound", err)
	}
}

// 「仅保存」是新增的可选管理模式，默认必须仍是纳入监控——
// 否则升级后所有既有服务器会悄悄停采，用户却以为还在监控。
func TestCreateServerMonitorDefaultsOn(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{Name: "a", Host: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if !s.MonitorEnabled {
		t.Error("未指定 monitor_enabled 时应默认纳入监控")
	}

	list, err := ListServers(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].MonitorEnabled {
		t.Errorf("ListServers 丢了监控开关: %+v", list)
	}
}

func TestCreateServerMonitorDisabled(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	off := false
	s, err := CreateServer(d, testMasterKey, CreateServerInput{
		Name: "shared", Host: "h", MonitorEnabled: &off,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.MonitorEnabled {
		t.Error("显式 false 应落成「仅保存」")
	}

	got, err := GetServer(d, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.MonitorEnabled {
		t.Error("GetServer 读回的开关与写入不一致")
	}
}

func TestUpdateServerMonitorToggle(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{
		Name: "a", Host: "a", AuthMethod: "password", Password: "pw",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 只改名称、不带开关：原值不能被顺手改掉（nil ≠ false）。
	s2, err := UpdateServer(d, testMasterKey, s.ID, UpdateServerInput{Name: "b", Host: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.MonitorEnabled {
		t.Error("未传 monitor_enabled 时不应改变原值")
	}

	off := false
	s3, err := UpdateServer(d, testMasterKey, s.ID, UpdateServerInput{
		Name: "b", Host: "a", MonitorEnabled: &off,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s3.MonitorEnabled {
		t.Error("显式 false 应切换为「仅保存」")
	}
}

func TestServerSudoElevatePersistsAndKeepsOnNil(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()

	s, err := CreateServer(d, testMasterKey, CreateServerInput{
		Name: "u", Host: "u", AuthMethod: "password", Password: "pw", SudoElevate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !s.SudoElevate {
		t.Fatal("创建时 sudo_elevate=true 未落库")
	}
	got, err := GetServer(d, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SudoElevate {
		t.Error("GetServer 未读回 sudo_elevate")
	}

	// 只改名称、不带开关：原值不能被顺手改掉（nil ≠ false）。
	s2, err := UpdateServer(d, testMasterKey, s.ID, UpdateServerInput{Name: "u2", Host: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.SudoElevate {
		t.Error("未传 sudo_elevate 时不应改变原值")
	}

	off := false
	s3, err := UpdateServer(d, testMasterKey, s.ID, UpdateServerInput{
		Name: "u2", Host: "u", SudoElevate: &off,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s3.SudoElevate {
		t.Error("显式 false 应关闭 sudo 提权")
	}
}
