package file

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanTransferSkipsSymlinksAndNested(t *testing.T) {
	client, _ := startTestSFTP(t)
	base := t.TempDir()
	root := filepath.Join(base, "src")
	writeTestFile(t, filepath.Join(root, "a.txt"), "hello")
	writeTestFile(t, filepath.Join(root, "sub", "b.txt"), "world!")
	if err := os.Symlink("/etc", filepath.Join(root, "linkdir")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	plan, err := ScanTransfer(context.Background(), client, root)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !plan.IsDir {
		t.Error("期望识别为目录")
	}
	if len(plan.Files) != 2 {
		t.Fatalf("files=%d, want 2", len(plan.Files))
	}
	if len(plan.Dirs) != 1 || plan.Dirs[0].Rel != "sub" {
		t.Errorf("dirs=%+v", plan.Dirs)
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0] != filepath.Join(root, "linkdir") {
		t.Errorf("skipped=%v", plan.Skipped)
	}
	if plan.TotalBytes != int64(len("hello")+len("world!")) {
		t.Errorf("total=%d", plan.TotalBytes)
	}
}

func TestScanTransferLimitPerFile(t *testing.T) {
	client, _ := startTestSFTP(t)
	p := filepath.Join(t.TempDir(), "big.bin")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxTransferFileSize + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	_, err = ScanTransfer(context.Background(), client, p)
	var tooLarge *TransferTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("期望 TransferTooLargeError，实际 %v", err)
	}
	if tooLarge.Total {
		t.Error("应为单文件超限")
	}
	if tooLarge.Path != p {
		t.Errorf("path=%s", tooLarge.Path)
	}
}

func TestScanTransferLimitTotal(t *testing.T) {
	client, _ := startTestSFTP(t)
	root := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// 6 个 100 MiB 稀疏文件 → 600 MiB，超过 500 MiB 总量上限。
	for i := 0; i < 6; i++ {
		f, err := os.Create(filepath.Join(root, "f"+string(rune('0'+i))))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(MaxTransferFileSize); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}

	_, err := ScanTransfer(context.Background(), client, root)
	var tooLarge *TransferTooLargeError
	if !errors.As(err, &tooLarge) || !tooLarge.Total {
		t.Fatalf("期望总量超限错误，实际 %v", err)
	}
}

func TestTransferFileAndConflict(t *testing.T) {
	srcClient, _ := startTestSFTP(t)
	dstClient, _ := startTestSFTP(t)
	base := t.TempDir()
	src := filepath.Join(base, "src.txt")
	writeTestFile(t, src, "payload")
	dst := filepath.Join(base, "dst.txt")

	plan, err := ScanTransfer(context.Background(), srcClient, src)
	if err != nil {
		t.Fatal(err)
	}
	plan.ToRoot = dst
	if err := CheckTransferTarget(dstClient, plan, false); err != nil {
		t.Fatalf("目标不存在应通过: %v", err)
	}
	if err := ExecuteTransfer(context.Background(), srcClient, dstClient, plan, false, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "payload" {
		t.Fatalf("dst content=%q err=%v", got, err)
	}

	// 目标已存在：未确认覆盖 → ErrTransferTargetExists
	plan2, err := ScanTransfer(context.Background(), srcClient, src)
	if err != nil {
		t.Fatal(err)
	}
	plan2.ToRoot = dst
	if err := CheckTransferTarget(dstClient, plan2, false); !errors.Is(err, ErrTransferTargetExists) {
		t.Fatalf("期望 ErrTransferTargetExists，实际 %v", err)
	}
	// 确认覆盖 → 通过，并覆盖内容
	if err := CheckTransferTarget(dstClient, plan2, true); err != nil {
		t.Fatalf("overwrite 应通过: %v", err)
	}
	writeTestFile(t, src, "new-payload")
	plan3, err := ScanTransfer(context.Background(), srcClient, src)
	if err != nil {
		t.Fatal(err)
	}
	plan3.ToRoot = dst
	if err := ExecuteTransfer(context.Background(), srcClient, dstClient, plan3, true, nil); err != nil {
		t.Fatalf("execute overwrite: %v", err)
	}
	got, _ = os.ReadFile(dst)
	if string(got) != "new-payload" {
		t.Fatalf("覆盖后 content=%q", got)
	}
}

func TestTransferDirectoryMergeAndProgress(t *testing.T) {
	srcClient, _ := startTestSFTP(t)
	dstClient, _ := startTestSFTP(t)
	base := t.TempDir()
	srcRoot := filepath.Join(base, "srcdir")
	writeTestFile(t, filepath.Join(srcRoot, "a.txt"), "new-a")
	writeTestFile(t, filepath.Join(srcRoot, "sub", "b.txt"), "bb")
	dstRoot := filepath.Join(base, "dstdir")
	writeTestFile(t, filepath.Join(dstRoot, "a.txt"), "old-a")
	writeTestFile(t, filepath.Join(dstRoot, "keep.txt"), "keep")

	plan, err := ScanTransfer(context.Background(), srcClient, srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	plan.ToRoot = dstRoot
	if err := CheckTransferTarget(dstClient, plan, true); err != nil {
		t.Fatalf("目录合并应允许覆盖: %v", err)
	}
	var last TransferProgress
	if err := ExecuteTransfer(context.Background(), srcClient, dstClient, plan, true, func(p TransferProgress) {
		last = p
	}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if last.CopiedBytes != plan.TotalBytes || last.FilesDone != 2 {
		t.Errorf("progress=%+v total=%d", last, plan.TotalBytes)
	}
	if got, _ := os.ReadFile(filepath.Join(dstRoot, "a.txt")); string(got) != "new-a" {
		t.Errorf("a.txt=%q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dstRoot, "sub", "b.txt")); string(got) != "bb" {
		t.Errorf("sub/b.txt=%q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dstRoot, "keep.txt")); string(got) != "keep" {
		t.Errorf("keep.txt 应保留，实际 %q", got)
	}
}

func TestTransferCancel(t *testing.T) {
	srcClient, _ := startTestSFTP(t)
	dstClient, _ := startTestSFTP(t)
	base := t.TempDir()
	src := filepath.Join(base, "c.txt")
	writeTestFile(t, src, "cancel-me")
	dst := filepath.Join(base, "out.txt")

	plan, err := ScanTransfer(context.Background(), srcClient, src)
	if err != nil {
		t.Fatal(err)
	}
	plan.ToRoot = dst
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = ExecuteTransfer(ctx, srcClient, dstClient, plan, false, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("期望 context.Canceled，实际 %v", err)
	}
	if _, statErr := os.Stat(dst); statErr == nil {
		t.Error("取消后不应留下目标文件")
	}
}
