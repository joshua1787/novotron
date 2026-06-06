import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:drift/drift.dart';

import '../../data/local/app_database.dart';
import 'sync_client.dart';

enum SyncCycleStatus { synced, retryScheduled, blocked, wiped }

class SyncCycleResult {
  const SyncCycleResult({
    required this.status,
    this.pendingEvents = 0,
    this.ackedEvents = 0,
    this.pulledEvents = 0,
    this.nextRetryAfter,
    this.blockedReason,
    this.message,
  });

  final SyncCycleStatus status;
  final int pendingEvents;
  final int ackedEvents;
  final int pulledEvents;
  final Duration? nextRetryAfter;
  final String? blockedReason;
  final String? message;
}

class SyncEngine {
  SyncEngine({required AppDatabase database, required SyncClient client})
    : _db = database,
      _client = client;

  static const syncStateId = 'default';
  static const cursorScope = 'outlet';

  final AppDatabase _db;
  final SyncClient _client;

  Future<SyncCycleResult> syncOnce({
    int protocolVersion = syncProtocolVersion,
  }) async {
    final blocked = await _forceUpgradeBlock();
    if (blocked != null) {
      return SyncCycleResult(
        status: SyncCycleStatus.blocked,
        blockedReason: blocked.blockedReason,
        message: blocked.message,
      );
    }

    final pending = await _pendingOutboxEvents();
    SyncPushResponse pushResponse = const SyncPushResponse(
      acks: [],
      lastAckedLocalSeq: 0,
    );
    if (pending.isNotEmpty) {
      try {
        pushResponse = await _client.push(
          pending.map(SyncPushEvent.fromOutbox).toList(growable: false),
        );
      } on DioException catch (error) {
        return _scheduleRetry(pending, error.message ?? 'sync push failed');
      } on Object catch (error) {
        return _scheduleRetry(pending, error.toString());
      }

      final signalResult = await _handleServerSignal(
        forceUpgrade: pushResponse.forceUpgrade,
        signal: pushResponse.signal,
        message: 'push response signalled ${pushResponse.signal}',
      );
      if (signalResult != null) {
        return signalResult;
      }

      await _ackOutboxEvents(pushResponse.acks);
    }

    final cursor = await _nextCursor();
    final pullResponse = await _client.pull(
      since: cursor,
      protocolVersion: protocolVersion,
    );
    final signalResult = await _handleServerSignal(
      forceUpgrade: pullResponse.forceUpgrade,
      signal: pullResponse.signal,
      message: 'pull response signalled ${pullResponse.signal}',
    );
    if (signalResult != null) {
      return signalResult;
    }

    await _storePulledEvents(pullResponse);
    await _setSyncState('SYNCED');

    return SyncCycleResult(
      status: SyncCycleStatus.synced,
      pendingEvents: pending.length,
      ackedEvents: pushResponse.acks.length,
      pulledEvents: pullResponse.events.length,
    );
  }

  Future<List<OutboxEvent>> _pendingOutboxEvents() async {
    final all =
        await (_db.select(_db.outboxEvents)..orderBy([
              (event) => OrderingTerm.asc(event.deviceId),
              (event) => OrderingTerm.asc(event.localSeq),
            ]))
            .get();
    return all
        .where((event) => event.status != 'ACKED')
        .toList(growable: false);
  }

  Future<int> _nextCursor() async {
    final row = await (_db.select(
      _db.syncCursors,
    )..where((cursor) => cursor.scope.equals(cursorScope))).getSingleOrNull();
    return row?.nextCursor ?? 0;
  }

  Future<void> _ackOutboxEvents(List<SyncPushAck> acks) async {
    final now = DateTime.now().toUtc();
    await _db.transaction(() async {
      for (final ack in acks) {
        await (_db.update(
          _db.outboxEvents,
        )..where((event) => event.id.equals(ack.eventId))).write(
          OutboxEventsCompanion(
            status: const Value('ACKED'),
            lastAttemptAt: Value(now),
          ),
        );
      }
    });
  }

  Future<void> _storePulledEvents(SyncPullResponse response) async {
    final now = DateTime.now().toUtc();
    await _db.transaction(() async {
      for (final event in response.events) {
        await _db
            .into(_db.serverEvents)
            .insertOnConflictUpdate(
              ServerEventsCompanion.insert(
                serverSeq: Value(event.serverSeq),
                eventId: event.eventId,
                deviceId: event.deviceId,
                eventType: event.type,
                payloadJson: jsonEncode(event.payload),
                receivedAt: event.serverSeqTs,
              ),
            );
      }

      await _db
          .into(_db.syncCursors)
          .insertOnConflictUpdate(
            SyncCursorsCompanion.insert(
              scope: cursorScope,
              nextCursor: Value(response.nextCursor),
              updatedAt: now,
            ),
          );
    });
  }

  Future<SyncCycleResult> _scheduleRetry(
    List<OutboxEvent> pending,
    String message,
  ) async {
    final now = DateTime.now().toUtc();
    var maxAttempts = 1;
    await _db.transaction(() async {
      for (final event in pending) {
        final attempts = event.attempts + 1;
        if (attempts > maxAttempts) {
          maxAttempts = attempts;
        }
        await (_db.update(
          _db.outboxEvents,
        )..where((row) => row.id.equals(event.id))).write(
          OutboxEventsCompanion(
            attempts: Value(attempts),
            lastAttemptAt: Value(now),
          ),
        );
      }
      await _setSyncState('RETRYING', message: message);
    });

    return SyncCycleResult(
      status: SyncCycleStatus.retryScheduled,
      pendingEvents: pending.length,
      nextRetryAfter: _retryBackoff(maxAttempts),
      message: message,
    );
  }

  Future<SyncCycleResult?> _handleServerSignal({
    required bool forceUpgrade,
    required String? signal,
    required String message,
  }) async {
    if (forceUpgrade || signal == forceUpgradeSignal) {
      await _setSyncState(
        'BLOCKED',
        blockedReason: forceUpgradeSignal,
        message: message,
      );
      return const SyncCycleResult(
        status: SyncCycleStatus.blocked,
        blockedReason: forceUpgradeSignal,
        message: 'sync protocol upgrade required',
      );
    }

    if (signal == wipeLocalSignal) {
      await wipeLocalData(reason: wipeLocalSignal);
      return const SyncCycleResult(
        status: SyncCycleStatus.wiped,
        blockedReason: wipeLocalSignal,
        message: 'local data wiped after device revocation',
      );
    }

    return null;
  }

  Future<SyncState?> _forceUpgradeBlock() async {
    final state = await (_db.select(
      _db.syncStates,
    )..where((state) => state.id.equals(syncStateId))).getSingleOrNull();
    if (state?.status == 'BLOCKED' &&
        state?.blockedReason == forceUpgradeSignal) {
      return state;
    }
    return null;
  }

  Future<void> wipeLocalData({required String reason}) async {
    final now = DateTime.now().toUtc();
    await _db.transaction(() async {
      await _db.delete(_db.localBillLines).go();
      await _db.delete(_db.localPayments).go();
      await _db.delete(_db.localBills).go();
      await _db.delete(_db.shiftSessions).go();
      await _db.delete(_db.outboxEvents).go();
      await _db.delete(_db.serverEvents).go();
      await _db.delete(_db.syncCursors).go();
      await _db.delete(_db.deviceIdentities).go();
      await _db.delete(_db.syncStates).go();
      await _db
          .into(_db.syncStates)
          .insert(
            SyncStatesCompanion.insert(
              id: syncStateId,
              status: 'WIPED',
              blockedReason: Value(reason),
              message: const Value('device revoked by server'),
              updatedAt: now,
            ),
          );
    });
  }

  Future<void> _setSyncState(
    String status, {
    String? blockedReason,
    String? message,
  }) async {
    await _db
        .into(_db.syncStates)
        .insertOnConflictUpdate(
          SyncStatesCompanion.insert(
            id: syncStateId,
            status: status,
            blockedReason: Value(blockedReason),
            message: Value(message),
            updatedAt: DateTime.now().toUtc(),
          ),
        );
  }

  Duration _retryBackoff(int attempts) {
    var seconds = 2;
    for (var i = 1; i < attempts; i++) {
      seconds *= 2;
      if (seconds >= 300) {
        return const Duration(minutes: 5);
      }
    }

    return Duration(seconds: seconds);
  }
}
