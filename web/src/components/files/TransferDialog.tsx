import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";

import { Button } from "@/components/ui/Button";
import { Dialog } from "@/components/ui/Dialog";
import { Field, Input, Select } from "@/components/ui/Form";
import { ApiError } from "@/lib/api";
import {
  cancelFileTransfer,
  createFileTransfer,
  getFileTransfer,
  joinPath,
  listFiles,
  type TransferJob,
} from "@/lib/files";
import { formatBytes } from "@/lib/format";
import { RemoteDirectoryPicker } from "@/components/files/RemoteDirectoryPicker";
import { useServers } from "@/lib/queries";
import type { FileEntry, Server } from "@/lib/types";

/**
 * 跨机复制（面板中转）对话框。
 *
 * 流程：填目标 → POST /api/files/transfer（overwrite=false）
 *   → 409 表示目标已存在，弹覆盖确认 → 带 overwrite=true 重试
 *   → 202 后轮询任务进度，可取消；完成后显示被跳过的符号链接。
 */
export function TransferDialog({
  open,
  sourceServer,
  entry,
  onClose,
  onDone,
}: {
  open: boolean;
  sourceServer: Server;
  entry: FileEntry | null;
  onClose: () => void;
  /** 任务完成后通知父组件刷新文件列表。 */
  onDone: () => void;
}) {
  const serversQ = useServers();
  const [targetId, setTargetId] = useState("");
  const [targetDir, setTargetDir] = useState("");
  const [targetName, setTargetName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [job, setJob] = useState<TransferJob | null>(null);
  const [loadingHome, setLoadingHome] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const onDoneRef = useRef(onDone);
  onDoneRef.current = onDone;

  const others = useMemo(
    () => (serversQ.data ?? []).filter((s) => s.id !== sourceServer.id),
    [serversQ.data, sourceServer.id],
  );

  // 打开 / 切换源条目时重置表单。
  useEffect(() => {
    if (!open) return;
    setTargetId("");
    setTargetDir("");
    setTargetName(entry?.name ?? "");
    setJob(null);
    setConfirming(false);
    setError(null);
    setBusy(false);
    setPickerOpen(false);
  }, [open, entry?.path, entry?.name]);

  // 选目标服务器后，取它的登录目录作为默认目标目录。
  useEffect(() => {
    if (!open || !targetId) return;
    let cancelled = false;
    setLoadingHome(true);
    listFiles(Number(targetId), "", { limit: 1 })
      .then((r) => {
        if (!cancelled) setTargetDir(r.home || r.path || "/");
      })
      .catch(() => {
        if (!cancelled) setTargetDir("/");
      })
      .finally(() => {
        if (!cancelled) setLoadingHome(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, targetId]);

  // 轮询任务进度（1s）。
  useEffect(() => {
    if (!open || !job) return;
    if (job.status !== "queued" && job.status !== "running") return;
    const jobId = job.job_id;
    const timer = window.setInterval(() => {
      void getFileTransfer(jobId)
        .then((next) => {
          setJob(next);
          if (next.status === "done") onDoneRef.current();
        })
        .catch((e) => {
          setError(e instanceof Error ? e.message : "查询任务进度失败");
        });
    }, 1000);
    return () => window.clearInterval(timer);
    // 只在 job_id / status 变化时重建定时器；每次轮询 setJob 不会重置。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, job?.job_id, job?.status]);

  if (!entry) return null;

  const toPath = joinPath(targetDir.trim() || "/", targetName.trim());

  const submit = async (overwrite: boolean) => {
    if (!targetId) {
      setError("请选择目标服务器");
      return;
    }
    const dir = targetDir.trim();
    if (!dir.startsWith("/")) {
      setError("目标目录需为绝对路径");
      return;
    }
    const name = targetName.trim();
    if (!name || name.includes("/")) {
      setError("目标名称不能为空且不能包含 /");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const j = await createFileTransfer({
        from_server_id: sourceServer.id,
        from_path: entry.path,
        to_server_id: Number(targetId),
        to_path: joinPath(dir, name),
        overwrite,
      });
      setConfirming(false);
      setJob(j);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setConfirming(true);
      } else {
        setError(e instanceof Error ? e.message : "创建任务失败");
      }
    } finally {
      setBusy(false);
    }
  };

  const cancelJob = async () => {
    if (!job) return;
    try {
      const next = await cancelFileTransfer(job.job_id);
      setJob(next);
    } catch (e) {
      setError(e instanceof Error ? e.message : "取消失败");
    }
  };

  const active = job && (job.status === "queued" || job.status === "running");
  const pct =
    job && job.total_bytes > 0
      ? Math.min(100, Math.round((job.copied_bytes / job.total_bytes) * 100))
      : job?.status === "done"
        ? 100
        : 0;

  const statusText = (j: TransferJob) => {
    switch (j.status) {
      case "queued":
        return "排队中…";
      case "running":
        return "复制中…";
      case "done":
        return "完成";
      case "failed":
        return `失败：${j.error ?? "未知错误"}`;
      case "cancelled":
        return "已取消";
    }
  };

  const footer = (() => {
    if (job) {
      if (active) {
        return (
          <Button size="sm" variant="secondary" onClick={() => void cancelJob()}>
            取消任务
          </Button>
        );
      }
      return (
        <>
          {job.status === "done" ? (
            <Link to={`/servers/${job.to_server_id}/files`} onClick={onClose}>
              <Button size="sm" variant="secondary">
                前往目标服务器
              </Button>
            </Link>
          ) : null}
          <Button size="sm" variant="primary" onClick={onClose}>
            关闭
          </Button>
        </>
      );
    }
    if (confirming) {
      return (
        <>
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => setConfirming(false)}>
            返回
          </Button>
          <Button size="sm" variant="primary" disabled={busy} onClick={() => void submit(true)}>
            覆盖并复制
          </Button>
        </>
      );
    }
    return (
      <>
        <Button size="sm" variant="secondary" onClick={onClose}>
          取消
        </Button>
        <Button size="sm" variant="primary" disabled={busy || loadingHome || others.length === 0} onClick={() => void submit(false)}>
          开始复制
        </Button>
      </>
    );
  })();

  return (
    <>
    <Dialog open={open} title="复制到其他服务器" description={`源：${sourceServer.name} · ${entry.path}`} onClose={onClose} footer={footer}>
      {job ? (
        <div className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <span className="font-mono text-mono-sm text-text-muted">
              {sourceServer.name}:{job.from_path} → {job.to_path}
            </span>
          </div>
          <div className="space-y-1.5">
            <div className="flex items-center justify-between text-caption text-text-muted">
              <span>{statusText(job)}</span>
              {job.status === "running" || job.status === "done" ? (
                <span className="tabular">
                  {formatBytes(job.copied_bytes)} / {formatBytes(job.total_bytes)}（{job.files_done}/{job.files_total} 个文件）
                </span>
              ) : null}
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-pill bg-surface-3">
              <div
                className={
                  job.status === "failed"
                    ? "h-full rounded-pill bg-danger"
                    : job.status === "done"
                      ? "h-full rounded-pill bg-ok"
                      : "h-full rounded-pill bg-accent"
                }
                style={{ width: `${pct}%` }}
              />
            </div>
            {job.current_path && job.status === "running" ? (
              <p className="truncate font-mono text-caption text-text-faint" title={job.current_path}>
                当前：{job.current_path}
              </p>
            ) : null}
            {job.error ? <p className="text-caption text-danger">{job.error}</p> : null}
          </div>
          {job.skipped && job.skipped.length > 0 ? (
            <div className="rounded-card border border-border bg-surface-2 px-3 py-2">
              <p className="text-caption text-text-muted">
                已跳过 {job.skipped.length} 个符号链接/特殊文件（未复制）：
              </p>
              <ul className="mt-1 max-h-32 space-y-0.5 overflow-y-auto font-mono text-caption text-text-faint">
                {job.skipped.map((s) => (
                  <li key={s} className="truncate" title={s}>
                    {s}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </div>
      ) : confirming ? (
        <div className="space-y-2">
          <p className="text-body text-text">目标已存在：</p>
          <p className="break-all rounded-control border border-border bg-surface-2 px-2.5 py-1.5 font-mono text-mono-sm text-text">
            {toPath}
          </p>
          <p className="text-body-sm text-text-muted">
            覆盖后目标中的同名文件会被替换；如果目标是目录则会合并（目标中独有的内容保留）。符号链接不会被跟随，会被跳过并在结果中列出。
          </p>
          {error ? <p className="text-caption text-danger">{error}</p> : null}
        </div>
      ) : (
        <div className="space-y-3">
          <Field label="目标服务器" htmlFor="tgt-server">
            <Select id="tgt-server" value={targetId} onChange={(e) => setTargetId(e.target.value)}>
              <option value="">请选择…</option>
              {others.map((s) => (
                <option key={s.id} value={String(s.id)}>
                  {s.name}（{s.host}）
                </option>
              ))}
            </Select>
          </Field>
          {others.length === 0 ? (
            <p className="text-caption text-text-faint">没有其它服务器可复制到（同机复制请用行内「复制」）。</p>
          ) : null}
          <Field label="目标目录" htmlFor="tgt-dir" hint={loadingHome ? "正在读取目标服务器登录目录…" : "绝对路径，不存在会自动创建；可右侧选择目录"}>
            <div className="flex items-center gap-2">
              <div className="min-w-0 flex-1">
                <Input
                  id="tgt-dir"
                  value={targetDir}
                  onChange={(e) => setTargetDir(e.target.value)}
                  placeholder="/root"
                  className="font-mono"
                />
              </div>
              <Button
                size="sm"
                variant="secondary"
                className="shrink-0"
                disabled={!targetId || busy || loadingHome}
                onClick={() => setPickerOpen(true)}
              >
                选择目录
              </Button>
            </div>
          </Field>
          <Field label={entry.dir ? "目标目录名" : "目标文件名"} htmlFor="tgt-name">
            <Input id="tgt-name" value={targetName} onChange={(e) => setTargetName(e.target.value)} className="font-mono" />
          </Field>
          <p className="text-caption text-text-faint">
            由面板中转（A、B 之间无需互通或免密）。单文件上限 100 MiB、单次总量上限 500 MiB，超出会提示改用其它方式（rsync/scp 或打包下载后上传）；任务全局串行，同一时刻只跑一个。符号链接会被跳过并在结果中列出。
          </p>
          {error ? <p className="text-caption text-danger">{error}</p> : null}
        </div>
      )}
    </Dialog>
    <RemoteDirectoryPicker
      open={pickerOpen && open}
      serverId={targetId ? Number(targetId) : null}
      initialPath={targetDir}
      onClose={() => setPickerOpen(false)}
      onPick={(p) => {
        setTargetDir(p);
        setPickerOpen(false);
      }}
    />
    </>
  );
}
