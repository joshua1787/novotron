import 'dart:typed_data';

import 'package:dio/dio.dart';

class ManagerTaskFeed {
  const ManagerTaskFeed({required this.tasks, required this.limit});

  factory ManagerTaskFeed.fromJson(Map<String, Object?> json) {
    final tasks = (json['tasks'] as List<Object?>? ?? const [])
        .cast<Map<String, Object?>>()
        .map(ManagerTask.fromJson)
        .toList(growable: false);

    return ManagerTaskFeed(tasks: tasks, limit: _asInt(json['limit']));
  }

  final List<ManagerTask> tasks;
  final int limit;
}

class ManagerTask {
  const ManagerTask({
    required this.id,
    required this.outletId,
    required this.assigneeStaffId,
    required this.title,
    required this.detail,
    required this.status,
    required this.createdAt,
    this.alertId,
    this.dueAt,
    this.completedAt,
    this.attachment,
  });

  factory ManagerTask.fromJson(Map<String, Object?> json) {
    return ManagerTask(
      id: json['id'] as String? ?? '',
      outletId: json['outlet_id'] as String? ?? '',
      alertId: json['alert_id'] as String?,
      assigneeStaffId: json['assignee_staff_id'] as String? ?? '',
      title: json['title'] as String? ?? '',
      detail: json['detail'] as String? ?? '',
      status: json['status'] as String? ?? '',
      dueAt: _date(json['due_at']),
      createdAt:
          _date(json['created_at']) ??
          DateTime.fromMillisecondsSinceEpoch(0, isUtc: true),
      completedAt: _date(json['completed_at']),
      attachment: json['attachment'] == null
          ? null
          : TaskAttachment.fromJson(json['attachment'] as Map<String, Object?>),
    );
  }

  final String id;
  final String outletId;
  final String? alertId;
  final String assigneeStaffId;
  final String title;
  final String detail;
  final String status;
  final DateTime? dueAt;
  final DateTime createdAt;
  final DateTime? completedAt;
  final TaskAttachment? attachment;
}

class TaskAttachment {
  const TaskAttachment({
    required this.objectKey,
    required this.filename,
    required this.contentType,
  });

  factory TaskAttachment.fromJson(Map<String, Object?> json) {
    return TaskAttachment(
      objectKey: json['object_key'] as String? ?? '',
      filename: json['filename'] as String? ?? '',
      contentType: json['content_type'] as String? ?? '',
    );
  }

  final String objectKey;
  final String filename;
  final String contentType;
}

class CreateTaskResult {
  const CreateTaskResult({required this.task, this.upload});

  factory CreateTaskResult.fromJson(Map<String, Object?> json) {
    return CreateTaskResult(
      task: ManagerTask.fromJson(
        json['task'] as Map<String, Object?>? ?? const {},
      ),
      upload: json['upload'] == null
          ? null
          : PresignedUpload.fromJson(json['upload'] as Map<String, Object?>),
    );
  }

  final ManagerTask task;
  final PresignedUpload? upload;
}

class PresignedUpload {
  const PresignedUpload({
    required this.url,
    required this.expiresAt,
    required this.headers,
  });

  factory PresignedUpload.fromJson(Map<String, Object?> json) {
    return PresignedUpload(
      url: json['url'] as String? ?? '',
      expiresAt:
          _date(json['expires_at']) ??
          DateTime.fromMillisecondsSinceEpoch(0, isUtc: true),
      headers: (json['headers'] as Map<String, Object?>? ?? const {}).map(
        (key, value) => MapEntry(key, value?.toString() ?? ''),
      ),
    );
  }

  final String url;
  final DateTime expiresAt;
  final Map<String, String> headers;
}

class ManagerApiClient {
  ManagerApiClient(this._dio, {this.tokenProvider});

  final Dio _dio;
  final Future<String?> Function()? tokenProvider;

  Future<ManagerTaskFeed> listTasks({String? outletId, String? status}) async {
    final response = await _dio.get<Map<String, Object?>>(
      '/v1/tasks',
      queryParameters: {
        if (outletId != null && outletId.isNotEmpty) 'outlet_id': outletId,
        if (status != null && status.isNotEmpty) 'status': status,
      },
      options: await _authOptions(),
    );

    return ManagerTaskFeed.fromJson(response.data ?? <String, Object?>{});
  }

  Future<CreateTaskResult> createTaskWithAttachment({
    required String outletId,
    required String assigneeStaffId,
    required String title,
    required String detail,
    required String filename,
    required String contentType,
    String? alertId,
  }) async {
    return createTask(
      outletId: outletId,
      assigneeStaffId: assigneeStaffId,
      title: title,
      detail: detail,
      filename: filename,
      contentType: contentType,
      alertId: alertId,
    );
  }

  Future<CreateTaskResult> createTask({
    required String outletId,
    required String assigneeStaffId,
    required String title,
    required String detail,
    String? alertId,
    String? filename,
    String? contentType,
  }) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/tasks',
      data: {
        'outlet_id': outletId,
        'assignee_staff_id': assigneeStaffId,
        'title': title,
        'detail': detail,
        if (alertId != null && alertId.trim().isNotEmpty)
          'alert_id': alertId.trim(),
        if (filename != null &&
            filename.trim().isNotEmpty &&
            contentType != null &&
            contentType.trim().isNotEmpty)
          'attachment': {
            'filename': filename.trim(),
            'content_type': contentType.trim(),
          },
      },
      options: await _authOptions(),
    );

    return CreateTaskResult.fromJson(response.data ?? <String, Object?>{});
  }

  Future<void> uploadAttachment({
    required PresignedUpload upload,
    required List<int> bytes,
  }) async {
    await _dio.putUri<void>(
      Uri.parse(upload.url),
      data: Uint8List.fromList(bytes),
      options: Options(
        contentType:
            upload.headers['content-type'] ??
            upload.headers['Content-Type'] ??
            'application/octet-stream',
        headers: upload.headers,
      ),
    );
  }

  Future<ManagerTask> completeTask(String taskId) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/tasks/$taskId/complete',
      options: await _authOptions(),
    );

    return ManagerTask.fromJson(response.data ?? <String, Object?>{});
  }

  Future<ManagerTask> cancelTask(String taskId) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/tasks/$taskId/cancel',
      options: await _authOptions(),
    );

    return ManagerTask.fromJson(response.data ?? <String, Object?>{});
  }

  Future<Options?> _authOptions() async {
    final token = await tokenProvider?.call();
    if (token == null || token.trim().isEmpty) {
      return null;
    }

    return Options(headers: {'Authorization': 'Bearer $token'});
  }
}

DateTime? _date(Object? value) {
  final raw = value?.toString();
  if (raw == null || raw.isEmpty) {
    return null;
  }
  return DateTime.tryParse(raw);
}

int _asInt(Object? value) {
  if (value is int) {
    return value;
  }
  if (value is num) {
    return value.round();
  }
  return int.tryParse(value?.toString() ?? '') ?? 0;
}
