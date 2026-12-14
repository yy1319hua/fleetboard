import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/errors/api_exception.dart';
import '../../../core/theme/design_tokens.dart';
import '../../overview/domain/bootstrap.dart';
import '../../servers/application/servers_provider.dart';
import '../application/file_browser_notifier.dart';
import '../data/files_repository.dart';
import '../domain/file_entry.dart';
import '../domain/file_sizes.dart';
import '../domain/files_error.dart';
import '../domain/remote_path.dart';
import '../domain/transfer_job.dart';
import 'remote_directory_picker.dart';

/// 跨机复制（面板中转）对话框。
///
/// 流程：选目标 → 创建任务（不覆盖）→ 409 时弹覆盖确认 →
/// 轮询进度（1s，可取消）→ 完成后显示跳过的符号链接。
Future<void> showFileTransferDialog({
  required BuildContext context,
  required int serverId,
  required FileEntry entry,
}) {
  return showDialog<void>(
    context: context,
    builder: (_) => _FileTransferDialog(serverId: serverId, entry: entry),
  );
}

class _FileTransferDialog extends ConsumerStatefulWidget {
  const _FileTransferDialog({required this.serverId, required this.entry});

  final int serverId;
  final FileEntry entry;

  @override
  ConsumerState<_FileTransferDialog> createState() => _FileTransferDialogState();
}

class _FileTransferDialogState extends ConsumerState<_FileTransferDialog> {
  int? _targetId;
  final TextEditingController _dirCtrl = TextEditingController();
  late final TextEditingController _nameCtrl;

  bool _confirming = false;
  bool _busy = false;
  String? _error;
  bool _loadingHome = false;
  TransferJob? _job;
  Timer? _poll;
  bool _polling = false;

  @override
  void initState() {
    super.initState();
    _nameCtrl = TextEditingController(text: widget.entry.name);
  }

  @override
  void dispose() {
    _poll?.cancel();
    _dirCtrl.dispose();
    _nameCtrl.dispose();
    super.dispose();
  }

  Future<void> _selectTarget(int? id) async {
    setState(() {
      _targetId = id;
      _error = null;
      _loadingHome = id != null;
    });
    if (id == null) return;
    try {
      final r = await ref.read(filesRepositoryProvider).list(id, '', limit: 1);
      if (!mounted || _targetId != id) return;
      _dirCtrl.text = r.home.isNotEmpty ? r.home : (r.path.isNotEmpty ? r.path : '/');
    } on Object {
      if (!mounted || _targetId != id) return;
      _dirCtrl.text = '/';
    } finally {
      if (mounted && _targetId == id) setState(() => _loadingHome = false);
    }
  }

  Future<void> _pickTargetDir() async {
    final targetId = _targetId;
    if (targetId == null) return;
    final picked = await showRemoteDirectoryPicker(
      context: context,
      serverId: targetId,
      initialPath: _dirCtrl.text.trim(),
    );
    if (picked != null && mounted) {
      setState(() => _dirCtrl.text = picked);
    }
  }

  Future<void> _submit(bool overwrite) async {
    final targetId = _targetId;
    if (targetId == null) {
      setState(() => _error = '请选择目标服务器');
      return;
    }
    final dir = _dirCtrl.text.trim();
    if (!dir.startsWith('/')) {
      setState(() => _error = '目标目录需为绝对路径');
      return;
    }
    final name = _nameCtrl.text.trim();
    if (name.isEmpty || name.contains('/')) {
      setState(() => _error = '目标名称不能为空且不能包含 /');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final job = await ref.read(filesRepositoryProvider).createTransfer(
            fromServerId: widget.serverId,
            fromPath: widget.entry.path,
            toServerId: targetId,
            toPath: joinRemotePath(dir, name),
            overwrite: overwrite,
          );
      if (!mounted) return;
      setState(() {
        _confirming = false;
        _job = job;
        _busy = false;
      });
      _startPolling();
    } on Object catch (e) {
      if (!mounted) return;
      if (apiCodeOf(e) == 409) {
        setState(() {
          _confirming = true;
          _busy = false;
        });
      } else {
        setState(() {
          _error = describeFilesError(e);
          _busy = false;
        });
      }
    }
  }

  void _startPolling() {
    _poll?.cancel();
    _poll = Timer.periodic(const Duration(seconds: 1), (_) => _pollOnce());
  }

  Future<void> _pollOnce() async {
    final job = _job;
    if (job == null || _polling) return;
    _polling = true;
    try {
      final next = await ref.read(filesRepositoryProvider).getTransfer(job.jobId);
      if (!mounted) return;
      setState(() => _job = next);
      if (!next.isActive) {
        _poll?.cancel();
        _poll = null;
        if (next.isDone) {
          ref.invalidate(fileBrowserProvider(next.toServerId));
        }
      }
    } on Object catch (e) {
      if (!mounted) return;
      setState(() => _error = describeFilesError(e));
    } finally {
      _polling = false;
    }
  }

  Future<void> _cancelJob() async {
    final job = _job;
    if (job == null) return;
    try {
      final next = await ref.read(filesRepositoryProvider).cancelTransfer(job.jobId);
      _poll?.cancel();
      _poll = null;
      if (mounted) setState(() => _job = next);
    } on Object catch (e) {
      if (mounted) setState(() => _error = describeFilesError(e));
    }
  }

  String _statusText(TransferJob j) {
    switch (j.status) {
      case 'queued':
        return '排队中…';
      case 'running':
        return '复制中…';
      case 'done':
        return '完成';
      case 'failed':
        return '失败：${j.error ?? '未知错误'}';
      case 'cancelled':
        return '已取消';
      default:
        return j.status;
    }
  }

  @override
  Widget build(BuildContext context) {
    final serversAsync = ref.watch(serversProvider);
    final job = _job;
    final theme = Theme.of(context);
    return AlertDialog(
      title: const Text('复制到其他服务器'),
      content: SizedBox(
        width: double.maxFinite,
        child: SingleChildScrollView(
          child: job != null
              ? _buildProgress(context, theme, job)
              : _confirming
                  ? _buildConfirm(context, theme)
                  : _buildForm(context, theme, serversAsync),
        ),
      ),
      actions: job != null
          ? _progressActions(context, job)
          : _confirming
              ? <Widget>[
                  TextButton(
                    onPressed: _busy
                        ? null
                        : () => setState(() {
                              _confirming = false;
                              _error = null;
                            }),
                    child: const Text('返回'),
                  ),
                  FilledButton(
                    onPressed: _busy ? null : () => _submit(true),
                    child: const Text('覆盖并复制'),
                  ),
                ]
              : <Widget>[
                  TextButton(
                    onPressed: () => Navigator.of(context).pop(),
                    child: const Text('取消'),
                  ),
                  FilledButton(
                    onPressed: _busy || _loadingHome ? null : () => _submit(false),
                    child: const Text('开始复制'),
                  ),
                ],
    );
  }

  List<Widget> _progressActions(BuildContext context, TransferJob job) {
    if (job.isActive) {
      return <Widget>[
        TextButton(
          onPressed: _cancelJob,
          child: const Text('取消任务'),
        ),
      ];
    }
    return <Widget>[
      FilledButton(
        onPressed: () => Navigator.of(context).pop(),
        child: const Text('关闭'),
      ),
    ];
  }

  Widget _buildProgress(BuildContext context, ThemeData theme, TransferJob job) {
    final pct = job.totalBytes > 0
        ? (job.copiedBytes / job.totalBytes).clamp(0.0, 1.0)
        : (job.isDone ? 1.0 : null);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Text(
          job.toPath,
          style: const TextStyle(fontFamily: 'monospace', fontSize: AppFontSizes.monoSm),
        ),
        const SizedBox(height: 12),
        Text(_statusText(job), style: theme.textTheme.bodyMedium),
        if (job.status == 'running' || job.status == 'done') ...<Widget>[
          const SizedBox(height: 4),
          Text(
            '${formatBytes(job.copiedBytes)} / ${formatBytes(job.totalBytes)} · '
            '${job.filesDone}/${job.filesTotal} 个文件',
            style: theme.textTheme.bodySmall,
          ),
        ],
        const SizedBox(height: 8),
        LinearProgressIndicator(value: pct),
        if (job.currentPath.isNotEmpty && job.status == 'running') ...<Widget>[
          const SizedBox(height: 6),
          Text(
            '当前：${job.currentPath}',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: theme.textTheme.bodySmall?.copyWith(fontFamily: 'monospace'),
          ),
        ],
        if (job.error != null && job.status == 'failed') ...<Widget>[
          const SizedBox(height: 8),
          Text(job.error!, style: TextStyle(color: theme.colorScheme.error)),
        ],
        if (job.skipped.isNotEmpty) ...<Widget>[
          const SizedBox(height: 12),
          Text(
            '已跳过 ${job.skipped.length} 个符号链接/特殊文件（未复制）：',
            style: theme.textTheme.bodySmall,
          ),
          const SizedBox(height: 4),
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 120),
            child: SingleChildScrollView(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  for (final p in job.skipped)
                    Text(
                      p,
                      style: theme.textTheme.bodySmall?.copyWith(
                        fontFamily: 'monospace',
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                ],
              ),
            ),
          ),
        ],
        if (_error != null) ...<Widget>[
          const SizedBox(height: 8),
          Text(_error!, style: TextStyle(color: theme.colorScheme.error)),
        ],
      ],
    );
  }

  Widget _buildConfirm(BuildContext context, ThemeData theme) {
    final toPath = joinRemotePath(_dirCtrl.text.trim(), _nameCtrl.text.trim());
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        const Text('目标已存在：'),
        const SizedBox(height: 4),
        Text(
          toPath,
          style: const TextStyle(fontFamily: 'monospace', fontSize: AppFontSizes.monoSm),
        ),
        const SizedBox(height: 8),
        Text(
          '覆盖后目标中的同名文件会被替换；如果目标是目录则会合并（目标中独有的内容保留）。'
          '符号链接不会被跟随，会被跳过并在结果中列出。',
          style: theme.textTheme.bodySmall,
        ),
        if (_error != null) ...<Widget>[
          const SizedBox(height: 8),
          Text(_error!, style: TextStyle(color: theme.colorScheme.error)),
        ],
      ],
    );
  }

  Widget _buildForm(
    BuildContext context,
    ThemeData theme,
    AsyncValue<List<Server>> serversAsync,
  ) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Text(
          '源：${widget.entry.path}',
          style: const TextStyle(fontFamily: 'monospace', fontSize: AppFontSizes.monoSm),
        ),
        const SizedBox(height: 12),
        serversAsync.when(
          loading: () => const Padding(
            padding: EdgeInsets.all(8),
            child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
          ),
          error: (e, _) => Text(
            '读取服务器列表失败：${describeApiError(e)}',
            style: TextStyle(color: theme.colorScheme.error),
          ),
          data: (servers) {
            final others = servers.where((s) => s.id != widget.serverId).toList();
            if (others.isEmpty) {
              return const Text('没有其它服务器可复制到（同机复制请用「复制」）。');
            }
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                DropdownButtonFormField<int>(
                  value: _targetId,
                  isExpanded: true,
                  decoration: const InputDecoration(
                    labelText: '目标服务器',
                    border: OutlineInputBorder(),
                  ),
                  items: [
                    for (final s in others)
                      DropdownMenuItem<int>(
                        value: s.id,
                        child: Text('${s.name}（${s.host}）', overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: _busy ? null : (v) => _selectTarget(v),
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: _dirCtrl,
                  enabled: !_busy,
                  decoration: InputDecoration(
                    labelText: '目标目录',
                    helperText: _loadingHome
                        ? '正在读取目标服务器登录目录…'
                        : '绝对路径，不存在会自动创建；可右侧选择目录',
                    border: const OutlineInputBorder(),
                    suffixIcon: IconButton(
                      tooltip: '选择目录',
                      icon: const Icon(Icons.folder_open_outlined),
                      onPressed: _busy || _loadingHome || _targetId == null
                          ? null
                          : _pickTargetDir,
                    ),
                  ),
                  style: const TextStyle(fontFamily: 'monospace', fontSize: AppFontSizes.mono),
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: _nameCtrl,
                  enabled: !_busy,
                  decoration: InputDecoration(
                    labelText: widget.entry.dir ? '目标目录名' : '目标文件名',
                    border: const OutlineInputBorder(),
                  ),
                  style: const TextStyle(fontFamily: 'monospace', fontSize: AppFontSizes.mono),
                ),
                const SizedBox(height: 12),
                Text(
                  '由面板中转（A、B 之间无需互通或免密）。单文件上限 100 MiB、单次总量上限 500 MiB，'
                  '超出会提示改用其它方式（rsync/scp 或打包下载后上传）；任务全局串行，同一时刻只跑一个。'
                  '符号链接会被跳过并在结果中列出。',
                  style: theme.textTheme.bodySmall,
                ),
              ],
            );
          },
        ),
        if (_error != null) ...<Widget>[
          const SizedBox(height: 8),
          Text(_error!, style: TextStyle(color: theme.colorScheme.error)),
        ],
      ],
    );
  }
}
