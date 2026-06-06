import 'dart:convert';

import 'package:dio/dio.dart';

import '../../data/local/app_database.dart';

const syncProtocolVersion = 4;
const forceUpgradeSignal = 'FORCE_UPGRADE';
const wipeLocalSignal = 'WIPE_LOCAL';

class SyncPushEvent {
  const SyncPushEvent({
    required this.eventId,
    required this.deviceId,
    required this.localSeq,
    required this.clientTs,
    required this.type,
    required this.schemaVersion,
    required this.payload,
  });

  factory SyncPushEvent.fromOutbox(OutboxEvent event) {
    return SyncPushEvent(
      eventId: event.id,
      deviceId: event.deviceId,
      localSeq: event.localSeq,
      clientTs: event.createdAt,
      type: event.eventType,
      schemaVersion: 1,
      payload: jsonDecode(event.payloadJson),
    );
  }

  final String eventId;
  final String deviceId;
  final int localSeq;
  final DateTime clientTs;
  final String type;
  final int schemaVersion;
  final Object? payload;

  Map<String, Object?> toJson() {
    return {
      'event_id': eventId,
      'device_id': deviceId,
      'local_seq': localSeq,
      'client_ts': clientTs.toUtc().toIso8601String(),
      'type': type,
      'schema_version': schemaVersion,
      'payload': payload,
    };
  }
}

class SyncPushAck {
  const SyncPushAck({
    required this.eventId,
    required this.localSeq,
    required this.serverSeq,
  });

  factory SyncPushAck.fromJson(Map<String, Object?> json) {
    return SyncPushAck(
      eventId: json['event_id'] as String,
      localSeq: json['local_seq'] as int,
      serverSeq: json['server_seq'] as int,
    );
  }

  final String eventId;
  final int localSeq;
  final int serverSeq;
}

class SyncPushResponse {
  const SyncPushResponse({
    required this.acks,
    required this.lastAckedLocalSeq,
    this.forceUpgrade = false,
    this.signal,
  });

  factory SyncPushResponse.fromJson(Map<String, Object?> json) {
    final acks = (json['acks'] as List<Object?>? ?? const [])
        .cast<Map<String, Object?>>()
        .map(SyncPushAck.fromJson)
        .toList(growable: false);

    return SyncPushResponse(
      acks: acks,
      lastAckedLocalSeq: json['last_acked_local_seq'] as int? ?? 0,
      forceUpgrade: json['force_upgrade'] as bool? ?? false,
      signal: json['signal'] as String?,
    );
  }

  final List<SyncPushAck> acks;
  final int lastAckedLocalSeq;
  final bool forceUpgrade;
  final String? signal;
}

class SyncPullEvent {
  const SyncPullEvent({
    required this.eventId,
    required this.deviceId,
    required this.localSeq,
    required this.serverSeq,
    required this.clientTs,
    required this.serverSeqTs,
    required this.type,
    required this.schemaVersion,
    required this.payload,
    this.staffId,
  });

  factory SyncPullEvent.fromJson(Map<String, Object?> json) {
    return SyncPullEvent(
      eventId: json['event_id'] as String,
      deviceId: json['device_id'] as String,
      staffId: json['staff_id'] as String?,
      localSeq: json['local_seq'] as int,
      serverSeq: json['server_seq'] as int,
      clientTs: DateTime.parse(json['client_ts'] as String).toUtc(),
      serverSeqTs: DateTime.parse(json['server_seq_ts'] as String).toUtc(),
      type: json['type'] as String,
      schemaVersion: json['schema_version'] as int,
      payload: json['payload'],
    );
  }

  final String eventId;
  final String deviceId;
  final String? staffId;
  final int localSeq;
  final int serverSeq;
  final DateTime clientTs;
  final DateTime serverSeqTs;
  final String type;
  final int schemaVersion;
  final Object? payload;
}

class SyncPullResponse {
  const SyncPullResponse({
    required this.events,
    required this.nextCursor,
    required this.forceUpgrade,
    this.signal,
  });

  factory SyncPullResponse.fromJson(Map<String, Object?> json) {
    final events = (json['events'] as List<Object?>? ?? const [])
        .cast<Map<String, Object?>>()
        .map(SyncPullEvent.fromJson)
        .toList(growable: false);

    return SyncPullResponse(
      events: events,
      nextCursor: json['next_cursor'] as int? ?? 0,
      forceUpgrade: json['force_upgrade'] as bool? ?? false,
      signal: json['signal'] as String?,
    );
  }

  final List<SyncPullEvent> events;
  final int nextCursor;
  final bool forceUpgrade;
  final String? signal;
}

class SyncClient {
  SyncClient(this._dio, {this.tokenProvider});

  factory SyncClient.withBaseUrl(
    String apiBaseUrl, {
    Future<String?> Function()? tokenProvider,
  }) {
    return SyncClient(
      Dio(BaseOptions(baseUrl: apiBaseUrl)),
      tokenProvider: tokenProvider,
    );
  }

  final Dio _dio;
  final Future<String?> Function()? tokenProvider;

  Future<SyncPushResponse> push(List<SyncPushEvent> events) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/sync/push',
      data: {'events': events.map((event) => event.toJson()).toList()},
      options: await _authOptions(),
    );

    return SyncPushResponse.fromJson(response.data ?? <String, Object?>{});
  }

  Future<SyncPullResponse> pull({
    required int since,
    int protocolVersion = syncProtocolVersion,
  }) async {
    final response = await _dio.get<Map<String, Object?>>(
      '/v1/sync/pull',
      queryParameters: {'since': since, 'protocol_version': protocolVersion},
      options: await _authOptions(),
    );

    return SyncPullResponse.fromJson(response.data ?? <String, Object?>{});
  }

  Future<Options?> _authOptions() async {
    final token = await tokenProvider?.call();
    if (token == null || token.trim().isEmpty) {
      return null;
    }

    return Options(headers: {'Authorization': 'Bearer $token'});
  }
}
