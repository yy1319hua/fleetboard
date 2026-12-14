package file

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

// 跨机复制（面板中转）的大小上限。
//
// 上限的用途是避免面板内存/带宽/SSH 会话被超大文件拖垮，超限时直接拒绝
// 并提示改用其它方式（rsync/scp 或打包下载后再上传）。
const (
	// MaxTransferFileSize 单文件上限 100 MiB。
	MaxTransferFileSize int64 = 100 << 20
	// MaxTransferTotalSize 单次任务总量上限 500 MiB。
	MaxTransferTotalSize int64 = 500 << 20
	// transferBufSize 流式转发的分块大小：每块读满就写，进度也按块刷新。
	transferBufSize = 256 << 10
)

// ErrTransferTargetExists 表示目标路径已存在，而调用方没有确认覆盖。
// API 层据此返回 409，由前端弹出覆盖确认框后再带 overwrite=true 重试。
var ErrTransferTargetExists = errors.New("目标路径已存在")

// TransferTooLargeError 表示源文件（单个或总量）超过允许的传输上限。
type TransferTooLargeError struct {
	Path  string // 触发上限的源路径（总量超限时为空）
	Size  int64  // 触发上限的文件大小（总量超限时为累计总量）
	Limit int64  // 对应上限
	Total bool   // 是否为总量超限
}

func (e *TransferTooLargeError) Error() string {
	if e.Total {
		return fmt.Sprintf("待复制内容总大小 %s 超过上限 %s，未开始复制；请改用其他方式（如 rsync/scp 或打包下载后上传）",
			humanSize(e.Size), humanSize(e.Limit))
	}
	return fmt.Sprintf("文件 %s 大小 %s 超过单文件上限 %s，未开始复制；请改用其他方式（如 rsync/scp 或打包下载后上传）",
		e.Path, humanSize(e.Size), humanSize(e.Limit))
}

func humanSize(n int64) string {
	const mb = 1 << 20
	if n >= mb {
		return fmt.Sprintf("%.0f MiB", float64(n)/float64(mb))
	}
	return fmt.Sprintf("%d 字节", n)
}

// TransferFile 是扫描结果中的一个待复制普通文件。
type TransferFile struct {
	Rel     string      // 相对源根的路径；单文件复制时为 ""
	Size    int64       // 字节数（扫描时）
	Perm    os.FileMode // 权限位
	UID     uint32
	GID     uint32
	ModTime time.Time
}

// TransferDir 是扫描结果中的一个待创建子目录（不含源根本身）。
type TransferDir struct {
	Rel     string
	Perm    os.FileMode
	UID     uint32
	GID     uint32
	ModTime time.Time
}

// TransferPlan 是对源路径扫描后的复制计划。
//
// 扫描与执行分开：扫描在同步请求里完成（超限/不存在立刻返回给用户），
// 执行在后台任务里按计划逐文件流式复制。
type TransferPlan struct {
	FromRoot   string
	ToRoot     string
	IsDir      bool
	Files      []TransferFile
	Dirs       []TransferDir
	Skipped    []string // 跳过的路径（符号链接、特殊文件）
	TotalBytes int64
	RootPerm   os.FileMode
	RootUID    uint32
	RootGID    uint32
	RootMod    time.Time
}

// ScanTransfer 扫描源路径，生成复制计划。
//
// 规则：
//   - 符号链接与特殊文件（设备/管道/套接字）一律跳过，路径记入 Skipped；
//   - 单文件超过 MaxTransferFileSize 或累计超过 MaxTransferTotalSize 直接报错，不拷一半；
//   - 源根本身是符号链接时同样只跳过、不跟随。
func ScanTransfer(ctx context.Context, src *sftp.Client, from string) (*TransferPlan, error) {
	if err := ValidatePath(from); err != nil {
		return nil, err
	}
	fi, err := src.Lstat(from)
	if err != nil {
		return nil, err
	}
	plan := &TransferPlan{
		FromRoot: from,
		RootPerm: fi.Mode().Perm(),
		RootMod:  fi.ModTime(),
	}
	if st, ok := fi.Sys().(*sftp.FileStat); ok {
		plan.RootUID, plan.RootGID = st.UID, st.GID
	}

	mode := fi.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		// 源根本身是链接：不跟随，整次任务视为「跳过」。
		plan.Skipped = append(plan.Skipped, from)
		return plan, nil
	case mode.IsDir():
		plan.IsDir = true
		if err := scanTransferDir(ctx, src, from, "", plan); err != nil {
			return nil, err
		}
		return plan, nil
	case mode.IsRegular():
		if err := addTransferFile(plan, from, "", fi); err != nil {
			return nil, err
		}
		return plan, nil
	default:
		plan.Skipped = append(plan.Skipped, from)
		return plan, nil
	}
}

func addTransferFile(plan *TransferPlan, absPath, rel string, fi os.FileInfo) error {
	size := fi.Size()
	if size > MaxTransferFileSize {
		return &TransferTooLargeError{Path: absPath, Size: size, Limit: MaxTransferFileSize}
	}
	if plan.TotalBytes+size > MaxTransferTotalSize {
		return &TransferTooLargeError{Size: plan.TotalBytes + size, Limit: MaxTransferTotalSize, Total: true}
	}
	plan.TotalBytes += size
	tf := TransferFile{
		Rel:     rel,
		Size:    size,
		Perm:    fi.Mode().Perm(),
		ModTime: fi.ModTime(),
	}
	if st, ok := fi.Sys().(*sftp.FileStat); ok {
		tf.UID, tf.GID = st.UID, st.GID
	}
	plan.Files = append(plan.Files, tf)
	return nil
}

func scanTransferDir(ctx context.Context, src *sftp.Client, dir, rel string, plan *TransferPlan) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	infos, err := src.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, fi := range infos {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := fi.Name()
		childRel := name
		if rel != "" {
			childRel = path.Join(rel, name)
		}
		childAbs := path.Join(dir, name)
		mode := fi.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			plan.Skipped = append(plan.Skipped, childAbs)
		case mode.IsDir():
			td := TransferDir{
				Rel:     childRel,
				Perm:    mode.Perm(),
				ModTime: fi.ModTime(),
			}
			if st, ok := fi.Sys().(*sftp.FileStat); ok {
				td.UID, td.GID = st.UID, st.GID
			}
			plan.Dirs = append(plan.Dirs, td)
			if err := scanTransferDir(ctx, src, childAbs, childRel, plan); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := addTransferFile(plan, childAbs, childRel, fi); err != nil {
				return err
			}
		default:
			plan.Skipped = append(plan.Skipped, childAbs)
		}
	}
	return nil
}

// isSFTPNotExist 判断 SFTP 错误是否为「路径不存在」。
// pkg/sftp 的 StatusError 既没有实现 os.IsNotExist，也没有实现 Is 方法，
// 只能按错误码/文案判断。
func isSFTPNotExist(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if se, ok := err.(*sftp.StatusError); ok && se.Code == uint32(sftp.ErrSSHFxNoSuchFile) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such file")
}

// CheckTransferTarget 在开始复制前检查目标路径。
//
//   - 目标不存在 → 通过；
//   - 目标存在且 overwrite=false → 返回 ErrTransferTargetExists（API 映射 409，前端弹确认框）；
//   - 目标存在且 overwrite=true → 只允许「同类型」覆盖：文件覆盖文件、目录合并目录；
//     若目标不是预期类型（或为符号链接）一律拒绝，避免写穿链接或覆盖目录。
func CheckTransferTarget(dst *sftp.Client, plan *TransferPlan, overwrite bool) error {
	if plan.ToRoot == "" {
		return ErrInvalidTarget
	}
	fi, err := dst.Lstat(plan.ToRoot)
	if err != nil {
		if isSFTPNotExist(err) {
			return nil
		}
		return err
	}
	if !overwrite {
		return ErrTransferTargetExists
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目标 %s 是符号链接，不允许覆盖", plan.ToRoot)
	}
	if plan.IsDir {
		if !fi.IsDir() {
			return fmt.Errorf("目标 %s 已存在且不是目录，无法复制目录过去", plan.ToRoot)
		}
		return nil
	}
	if fi.IsDir() {
		return fmt.Errorf("目标 %s 已存在且是目录，无法用文件覆盖", plan.ToRoot)
	}
	return nil
}

// ErrInvalidTarget 表示目标路径非法。
var ErrInvalidTarget = errors.New("目标路径非法")

// TransferProgress 是执行过程中的进度快照（由调用方回调，自行加锁）。
type TransferProgress struct {
	CopiedBytes int64
	FilesDone   int
	CurrentPath string
}

// ExecuteTransfer 按计划把源端内容流式复制到目标端。
//
// 文件写入采用「同目录临时文件 → 完成后 rename 替换」：中途失败/取消不会
// 留下半截文件覆盖目标。目录合并时同名文件覆盖、其余保留。
// onProgress 在每块数据写入后被调用（可能很频繁，请自行节流/加锁）。
func ExecuteTransfer(
	ctx context.Context,
	src, dst *sftp.Client,
	plan *TransferPlan,
	overwrite bool,
	onProgress func(TransferProgress),
) error {
	var (
		copied   int64
		filesOK  int
		curPath  string
		progress = func() {
			if onProgress != nil {
				onProgress(TransferProgress{CopiedBytes: copied, FilesDone: filesOK, CurrentPath: curPath})
			}
		}
	)

	if plan.IsDir {
		if err := dst.MkdirAll(plan.ToRoot); err != nil {
			return fmt.Errorf("创建目标目录 %s 失败: %w", plan.ToRoot, err)
		}
		// 先建子目录（扫描时是前序遍历，父目录总在子目录之前）。
		for _, d := range plan.Dirs {
			to := path.Join(plan.ToRoot, d.Rel)
			if err := dst.MkdirAll(to); err != nil {
				return fmt.Errorf("创建目标目录 %s 失败: %w", to, err)
			}
		}
	} else if len(plan.Files) > 0 {
		// 目标文件的父目录若不存在则先建。
		parent := path.Dir(plan.ToRoot)
		if err := dst.MkdirAll(parent); err != nil {
			return fmt.Errorf("创建目标目录 %s 失败: %w", parent, err)
		}
	}

	for _, f := range plan.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		srcPath := plan.FromRoot
		dstPath := plan.ToRoot
		if plan.IsDir {
			srcPath = path.Join(plan.FromRoot, f.Rel)
			dstPath = path.Join(plan.ToRoot, f.Rel)
		}
		curPath = f.Rel
		if curPath == "" {
			curPath = path.Base(plan.FromRoot)
		}
		progress()

		if err := copyTransferFile(ctx, src, dst, srcPath, dstPath, f, overwrite, func(n int64) {
			copied += n
			progress()
		}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("复制 %s 失败: %w", srcPath, err)
		}
		filesOK++
		progress()
	}

	// 收尾：子目录/文件的时间与权限按源还原（best-effort），子目录从深到浅。
	if plan.IsDir {
		for i := len(plan.Dirs) - 1; i >= 0; i-- {
			d := plan.Dirs[i]
			to := path.Join(plan.ToRoot, d.Rel)
			applyMeta(dst, to, d.Perm, d.UID, d.GID, d.ModTime)
		}
		if plan.RootPerm != 0 {
			applyMeta(dst, plan.ToRoot, plan.RootPerm, plan.RootUID, plan.RootGID, plan.RootMod)
		}
	}
	return nil
}

func applyMeta(dst *sftp.Client, p string, perm os.FileMode, uid, gid uint32, mod time.Time) {
	if perm != 0 {
		_ = dst.Chmod(p, perm)
	}
	if uid != 0 || gid != 0 {
		_ = dst.Chown(p, int(uid), int(gid))
	}
	if !mod.IsZero() {
		_ = dst.Chtimes(p, mod, mod)
	}
}

func copyTransferFile(
	ctx context.Context,
	src, dst *sftp.Client,
	srcPath, dstPath string,
	f TransferFile,
	overwrite bool,
	onChunk func(n int64),
) error {
	in, err := src.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	if !overwrite {
		if _, err := dst.Lstat(dstPath); err == nil {
			return ErrTransferTargetExists
		} else if !isSFTPNotExist(err) {
			return err
		}
	}

	dir := path.Dir(dstPath)
	base := path.Base(dstPath)
	tmp := path.Join(dir, "."+base+".fleetboard.transfer.tmp")
	_ = dst.Remove(tmp) // 清理历史残留

	out, err := dst.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = out.Close()
		_ = dst.Remove(tmp)
	}

	buf := make([]byte, transferBufSize)
	for {
		if err := ctx.Err(); err != nil {
			cleanup()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				cleanup()
				return werr
			}
			if onChunk != nil {
				onChunk(int64(n))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanup()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		_ = dst.Remove(tmp)
		return err
	}

	_ = dst.Chmod(tmp, f.Perm)
	if f.UID != 0 || f.GID != 0 {
		_ = dst.Chown(tmp, int(f.UID), int(f.GID))
	}
	if !f.ModTime.IsZero() {
		_ = dst.Chtimes(tmp, f.ModTime, f.ModTime)
	}
	if err := replaceFile(dst, tmp, dstPath); err != nil {
		_ = dst.Remove(tmp)
		return err
	}
	return nil
}
