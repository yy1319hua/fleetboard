import { useCallback, useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/Button";
import { Dialog } from "@/components/ui/Dialog";
import { listFiles, parentPath } from "@/lib/files";
import type { FileEntry } from "@/lib/types";

/**
 * 在目标服务器上选择目录的弹窗（只列子目录）。
 * 点击目录进入；「选择当前目录」把当前路径回填给调用方。
 */
export function RemoteDirectoryPicker({
  open,
  serverId,
  initialPath,
  onClose,
  onPick,
}: {
  open: boolean;
  serverId: number | null;
  initialPath?: string;
  onClose: () => void;
  onPick: (path: string) => void;
}) {
  const [path, setPath] = useState("");
  const [dirs, setDirs] = useState<FileEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const seqRef = useRef(0);

  const load = useCallback(
    async (wanted: string) => {
      if (serverId == null) return;
      const token = ++seqRef.current;
      setLoading(true);
      setError(null);
      setNotice(null);
      const target = wanted.trim();
      try {
        const r = await listFiles(serverId, target, { limit: 500 });
        if (token !== seqRef.current) return;
        setPath(r.path || target || "/");
        setDirs(r.entries.filter((e) => e.dir));
      } catch (e) {
        if (token !== seqRef.current) return;
        const msg = e instanceof Error ? e.message : "读取目录失败";
        if (target === "") {
          setError(msg);
          return;
        }
        // 读取失败（权限不足/目录不存在）时回退到该服务器登录目录并提示。
        try {
          const r = await listFiles(serverId, "", { limit: 500 });
          if (token !== seqRef.current) return;
          setPath(r.path || r.home || "/");
          setDirs(r.entries.filter((e) => e.dir));
          setNotice(`无法读取 ${target}（${msg}），已回退到登录目录`);
        } catch (e2) {
          if (token !== seqRef.current) return;
          setError(e2 instanceof Error ? e2.message : "读取目录失败");
        }
      } finally {
        if (token === seqRef.current) setLoading(false);
      }
    },
    [serverId],
  );

  useEffect(() => {
    if (!open || serverId == null) return;
    setPath("");
    setDirs([]);
    setError(null);
    setNotice(null);
    void load(initialPath ?? "");
    // 仅在打开时按当时的目标服务器/起始路径加载一次。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, serverId]);

  return (
    <Dialog
      open={open}
      title="选择目标目录"
      onClose={onClose}
      footer={
        <>
          <Button size="sm" variant="secondary" onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={loading || !!error || !path}
            onClick={() => onPick(path)}
          >
            选择当前目录
          </Button>
        </>
      }
    >
      <div className="space-y-2">
        <div className="flex items-center gap-2">
          <span
            className="min-w-0 flex-1 truncate font-mono text-mono text-text"
            title={path || "/"}
          >
            {path || "/"}
          </span>
          <Button
            size="sm"
            variant="secondary"
            disabled={loading || !path || path === "/"}
            onClick={() => void load(parentPath(path))}
          >
            上一级
          </Button>
        </div>
        {notice ? <p className="text-caption text-danger">{notice}</p> : null}
        <div className="max-h-72 overflow-y-auto rounded-control border border-border">
          {loading ? (
            <p className="px-3 py-6 text-center text-caption text-text-faint">加载中…</p>
          ) : error ? (
            <div className="space-y-2 px-3 py-6 text-center">
              <p className="text-caption text-danger">{error}</p>
              <Button size="sm" variant="secondary" onClick={() => void load(path)}>
                重试
              </Button>
            </div>
          ) : dirs.length === 0 ? (
            <p className="px-3 py-6 text-center text-caption text-text-faint">此目录下没有子目录</p>
          ) : (
            <ul className="divide-y divide-border">
              {dirs.map((d) => (
                <li key={d.path}>
                  <button
                    type="button"
                    onClick={() => void load(d.path)}
                    className="flex w-full items-center gap-2 px-3 py-2 text-left text-body text-text transition-colors hover:bg-surface-2"
                  >
                    <svg
                      viewBox="0 0 24 24"
                      aria-hidden="true"
                      className="h-4 w-4 shrink-0 text-accent"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                    >
                      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
                    </svg>
                    <span className="min-w-0 flex-1 truncate font-mono text-mono">{d.name}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <p className="text-caption text-text-faint">
          只列出子目录；点击进入，选择后回填到「目标目录」。
        </p>
      </div>
    </Dialog>
  );
}
