/// 跨机复制任务状态（面板中转，全局串行队列）。
///
/// 对齐后端 `transferJobView`（snake_case）。
class TransferJob {
  const TransferJob({
    required this.jobId,
    required this.status,
    required this.fromServerId,
    required this.fromPath,
    required this.toServerId,
    required this.toPath,
    required this.overwrite,
    required this.totalBytes,
    required this.copiedBytes,
    required this.filesTotal,
    required this.filesDone,
    required this.currentPath,
    required this.skipped,
    this.error,
  });

  final String jobId;

  /// queued / running / done / failed / cancelled
  final String status;
  final int fromServerId;
  final String fromPath;
  final int toServerId;
  final String toPath;
  final bool overwrite;
  final int totalBytes;
  final int copiedBytes;
  final int filesTotal;
  final int filesDone;
  final String currentPath;

  /// 被跳过的符号链接/特殊文件（绝对路径）。
  final List<String> skipped;
  final String? error;

  bool get isActive => status == 'queued' || status == 'running';
  bool get isDone => status == 'done';

  factory TransferJob.fromJson(Map<String, dynamic> json) {
    final rawSkipped = json['skipped'];
    return TransferJob(
      jobId: (json['job_id'] as String?) ?? '',
      status: (json['status'] as String?) ?? 'failed',
      fromServerId: (json['from_server_id'] as num?)?.toInt() ?? 0,
      fromPath: (json['from_path'] as String?) ?? '',
      toServerId: (json['to_server_id'] as num?)?.toInt() ?? 0,
      toPath: (json['to_path'] as String?) ?? '',
      overwrite: json['overwrite'] == true,
      totalBytes: (json['total_bytes'] as num?)?.toInt() ?? 0,
      copiedBytes: (json['copied_bytes'] as num?)?.toInt() ?? 0,
      filesTotal: (json['files_total'] as num?)?.toInt() ?? 0,
      filesDone: (json['files_done'] as num?)?.toInt() ?? 0,
      currentPath: (json['current_path'] as String?) ?? '',
      skipped: rawSkipped is List
          ? rawSkipped.whereType<String>().toList(growable: false)
          : const <String>[],
      error: (json['error'] as String?)?.trim().isEmpty == true
          ? null
          : json['error'] as String?,
    );
  }
}
