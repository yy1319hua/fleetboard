import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/theme/design_tokens.dart';
import '../data/files_repository.dart';
import '../domain/file_entry.dart';
import '../domain/files_error.dart';
import '../domain/remote_path.dart';

/// 在目标服务器上选择目录的弹窗（只列子目录）。
///
/// 返回选中的绝对路径；取消返回 null。
Future<String?> showRemoteDirectoryPicker({
  required BuildContext context,
  required int serverId,
  String? initialPath,
}) {
  return showDialog<String>(
    context: context,
    builder: (_) => _RemoteDirectoryPickerDialog(
      serverId: serverId,
      initialPath: initialPath,
    ),
  );
}

class _RemoteDirectoryPickerDialog extends ConsumerStatefulWidget {
  const _RemoteDirectoryPickerDialog({
    required this.serverId,
    required this.initialPath,
  });

  final int serverId;
  final String? initialPath;

  @override
  ConsumerState<_RemoteDirectoryPickerDialog> createState() =>
      _RemoteDirectoryPickerDialogState();
}

class _RemoteDirectoryPickerDialogState
    extends ConsumerState<_RemoteDirectoryPickerDialog> {
  String _path = '';
  List<FileEntry> _dirs = const <FileEntry>[];
  bool _loading = true;
  String? _error;
  String? _notice;
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    _load(widget.initialPath?.trim() ?? '');
  }

  Future<void> _load(String wanted) async {
    final token = ++_seq;
    setState(() {
      _loading = true;
      _error = null;
      _notice = null;
    });
    try {
      final r = await ref
          .read(filesRepositoryProvider)
          .list(widget.serverId, wanted, limit: 500);
      if (!mounted || token != _seq) return;
      setState(() {
        _path = r.path.isNotEmpty ? r.path : (wanted.isEmpty ? '/' : wanted);
        _dirs = r.entries.where((e) => e.dir).toList();
        _loading = false;
      });
    } on Object catch (e) {
      if (!mounted || token != _seq) return;
      if (wanted.isEmpty) {
        setState(() {
          _error = describeFilesError(e);
          _loading = false;
        });
        return;
      }
      // 读取失败（权限不足/目录不存在）时回退到该服务器登录目录并提示。
      try {
        final r =
            await ref.read(filesRepositoryProvider).list(widget.serverId, '', limit: 500);
        if (!mounted || token != _seq) return;
        setState(() {
          _path = r.path.isNotEmpty ? r.path : (r.home.isNotEmpty ? r.home : '/');
          _dirs = r.entries.where((e) => e.dir).toList();
          _notice = '无法读取 $wanted（${describeFilesError(e)}），已回退到登录目录';
          _loading = false;
        });
      } on Object catch (e2) {
        if (!mounted || token != _seq) return;
        setState(() {
          _error = describeFilesError(e2);
          _loading = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final canGoUp = !_loading && _path.isNotEmpty && _path != '/';
    return AlertDialog(
      title: const Text('选择目标目录'),
      content: SizedBox(
        width: double.maxFinite,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    _path.isEmpty ? '/' : _path,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.bodyMedium?.copyWith(
                      fontFamily: 'monospace',
                      fontSize: AppFontSizes.mono,
                    ),
                  ),
                ),
                IconButton(
                  tooltip: '上一级',
                  icon: const Icon(Icons.arrow_upward),
                  onPressed: canGoUp ? () => _load(parentOf(_path)) : null,
                ),
              ],
            ),
            if (_notice != null)
              Padding(
                padding: const EdgeInsets.only(bottom: 4),
                child: Text(
                  _notice!,
                  style: theme.textTheme.bodySmall
                      ?.copyWith(color: theme.colorScheme.error),
                ),
              ),
            const Divider(height: 1),
            SizedBox(
              height: 260,
              child: _loading
                  ? const Center(
                      child: CircularProgressIndicator(strokeWidth: 2))
                  : _error != null
                      ? Center(
                          child: Column(
                            mainAxisSize: MainAxisSize.min,
                            children: <Widget>[
                              Text(
                                _error!,
                                textAlign: TextAlign.center,
                                style: theme.textTheme.bodySmall
                                    ?.copyWith(color: theme.colorScheme.error),
                              ),
                              const SizedBox(height: 8),
                              TextButton(
                                onPressed: () => _load(_path),
                                child: const Text('重试'),
                              ),
                            ],
                          ),
                        )
                      : _dirs.isEmpty
                          ? Center(
                              child: Text(
                                '此目录下没有子目录',
                                style: theme.textTheme.bodySmall,
                              ),
                            )
                          : ListView.separated(
                              itemCount: _dirs.length,
                              separatorBuilder: (_, __) =>
                                  const Divider(height: 1),
                              itemBuilder: (context, i) {
                                final d = _dirs[i];
                                return ListTile(
                                  dense: true,
                                  leading: Icon(
                                    Icons.folder_outlined,
                                    color: theme.colorScheme.primary,
                                  ),
                                  title: Text(
                                    d.name,
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                  ),
                                  onTap: () => _load(d.path),
                                );
                              },
                            ),
            ),
          ],
        ),
      ),
      actions: <Widget>[
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _loading || _error != null || _path.isEmpty
              ? null
              : () => Navigator.of(context).pop(_path),
          child: const Text('选择当前目录'),
        ),
      ],
    );
  }
}
