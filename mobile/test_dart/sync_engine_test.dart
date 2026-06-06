import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:drift/drift.dart' show Value;
import 'package:drift/native.dart';
import 'package:novotron_mobile/src/data/local/app_database.dart';
import 'package:novotron_mobile/src/features/pos/local_bill_repository.dart';
import 'package:novotron_mobile/src/features/sync/device_identity.dart';
import 'package:novotron_mobile/src/features/sync/sync_client.dart';
import 'package:novotron_mobile/src/features/sync/sync_engine.dart';
import 'package:test/test.dart';

void main() {
  test(
    'sync retries, acks pending events, pulls catch-up, and replays idempotently',
    () async {
      var pushCalls = 0;
      final uniqueEventIds = <String>{};

      final server = await _serve((request) async {
        if (request.method == 'POST' && request.uri.path == '/v1/sync/push') {
          pushCalls++;
          final body = await _readJson(request);
          final events = (body['events'] as List<Object?>)
              .cast<Map<String, Object?>>();

          if (pushCalls == 1) {
            await _writeJson(request, HttpStatus.internalServerError, {
              'error': 'temporary failure',
            });
            return;
          }

          final acks = events
              .map((event) {
                uniqueEventIds.add(event['event_id'] as String);
                return {
                  'event_id': event['event_id'],
                  'local_seq': event['local_seq'],
                  'server_seq': 500 + (event['local_seq'] as int),
                };
              })
              .toList(growable: false);

          await _writeJson(request, HttpStatus.ok, {
            'acks': acks,
            'last_acked_local_seq': 1,
          });
          return;
        }

        if (request.method == 'GET' && request.uri.path == '/v1/sync/pull') {
          final since = int.parse(request.uri.queryParameters['since'] ?? '0');
          await _writeJson(request, HttpStatus.ok, {
            'events': since < 701
                ? [
                    {
                      'event_id': 'server-event-1',
                      'device_id': 'device-2',
                      'local_seq': 11,
                      'server_seq': 701,
                      'client_ts': DateTime.utc(
                        2026,
                        6,
                        6,
                        10,
                      ).toIso8601String(),
                      'server_seq_ts': DateTime.utc(
                        2026,
                        6,
                        6,
                        10,
                        1,
                      ).toIso8601String(),
                      'type': 'BILL.CREATED',
                      'schema_version': 1,
                      'payload': {'bill_id': 'remote-bill'},
                    },
                  ]
                : [],
            'next_cursor': since < 701 ? 701 : since,
            'force_upgrade': false,
          });
          return;
        }

        await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
      });
      addTearDown(() => server.close(force: true));

      final db = AppDatabase(NativeDatabase.memory());
      addTearDown(db.close);
      final repo = LocalBillRepository(db);
      await _createOfflineBill(repo);

      final engine = SyncEngine(database: db, client: _syncClient(server));

      final retry = await engine.syncOnce();
      expect(retry.status, SyncCycleStatus.retryScheduled);
      expect(retry.pendingEvents, 3);
      expect(retry.nextRetryAfter, const Duration(seconds: 2));

      final afterFailure = await db.select(db.outboxEvents).get();
      expect(afterFailure.map((event) => event.attempts), everyElement(1));
      expect(
        afterFailure.map((event) => event.status),
        everyElement('PENDING'),
      );

      final synced = await engine.syncOnce();
      expect(synced.status, SyncCycleStatus.synced);
      expect(synced.ackedEvents, 3);
      expect(synced.pulledEvents, 1);
      expect(uniqueEventIds, hasLength(3));

      final afterAck = await db.select(db.outboxEvents).get();
      expect(afterAck.map((event) => event.status), everyElement('ACKED'));
      final pulled = await db.select(db.serverEvents).get();
      expect(pulled.single.eventId, 'server-event-1');
      final cursor = await db.select(db.syncCursors).getSingle();
      expect(cursor.nextCursor, 701);

      await (db.update(db.outboxEvents)
            ..where((event) => event.id.equals(afterAck.first.id)))
          .write(const OutboxEventsCompanion(status: Value('PENDING')));

      final replayed = await engine.syncOnce();
      expect(replayed.status, SyncCycleStatus.synced);
      expect(uniqueEventIds, hasLength(3));
      expect(pushCalls, 3);
    },
  );

  test('force upgrade blocks later sync attempts before network IO', () async {
    var httpCalls = 0;
    final server = await _serve((request) async {
      httpCalls++;
      if (request.method == 'POST' && request.uri.path == '/v1/sync/push') {
        final body = await _readJson(request);
        final events = (body['events'] as List<Object?>)
            .cast<Map<String, Object?>>();
        await _writeJson(request, HttpStatus.ok, {
          'acks': events
              .map(
                (event) => {
                  'event_id': event['event_id'],
                  'local_seq': event['local_seq'],
                  'server_seq': 900 + (event['local_seq'] as int),
                },
              )
              .toList(growable: false),
          'last_acked_local_seq': 3,
        });
        return;
      }

      if (request.method == 'GET' && request.uri.path == '/v1/sync/pull') {
        await _writeJson(request, HttpStatus.ok, {
          'events': [],
          'next_cursor': 0,
          'force_upgrade': true,
          'signal': forceUpgradeSignal,
        });
        return;
      }

      await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
    });
    addTearDown(() => server.close(force: true));

    final db = AppDatabase(NativeDatabase.memory());
    addTearDown(db.close);
    await _createOfflineBill(LocalBillRepository(db));

    final engine = SyncEngine(database: db, client: _syncClient(server));

    final blocked = await engine.syncOnce();
    expect(blocked.status, SyncCycleStatus.blocked);
    expect(blocked.blockedReason, forceUpgradeSignal);
    expect(httpCalls, 2);

    final blockedAgain = await engine.syncOnce();
    expect(blockedAgain.status, SyncCycleStatus.blocked);
    expect(httpCalls, 2);
  });

  test('wipe signal clears local state after revocation', () async {
    final server = await _serve((request) async {
      if (request.method == 'POST' && request.uri.path == '/v1/sync/push') {
        await _writeJson(request, HttpStatus.ok, {
          'acks': [],
          'last_acked_local_seq': 0,
          'signal': wipeLocalSignal,
        });
        return;
      }

      await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
    });
    addTearDown(() => server.close(force: true));

    final db = AppDatabase(NativeDatabase.memory());
    addTearDown(db.close);
    await _createOfflineBill(LocalBillRepository(db));
    await DeviceIdentityRepository(db).loadOrCreate();

    final engine = SyncEngine(database: db, client: _syncClient(server));
    final wiped = await engine.syncOnce();

    expect(wiped.status, SyncCycleStatus.wiped);
    expect(await db.select(db.localBills).get(), isEmpty);
    expect(await db.select(db.outboxEvents).get(), isEmpty);
    expect(await db.select(db.deviceIdentities).get(), isEmpty);
    final state = await db.select(db.syncStates).getSingle();
    expect(state.status, 'WIPED');
    expect(state.blockedReason, wipeLocalSignal);
  });

  test('device identity is generated once and paired by code', () async {
    String? submittedPublicKey;
    final server = await _serve((request) async {
      if (request.method == 'POST' && request.uri.path == '/v1/devices/pair') {
        final body = await _readJson(request);
        expect(body['code'], '123456');
        submittedPublicKey = body['public_key'] as String;
        await _writeJson(request, HttpStatus.created, {
          'device_id': 'device-1',
          'device_token': 'token-1',
          'token_type': 'Bearer',
          'expires_in': 31536000,
        });
        return;
      }

      await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
    });
    addTearDown(() => server.close(force: true));

    final db = AppDatabase(NativeDatabase.memory());
    addTearDown(db.close);
    final identities = DeviceIdentityRepository(db);

    final first = await identities.loadOrCreate();
    final second = await identities.loadOrCreate();
    expect(second.publicKey, first.publicKey);

    final pairing = await DevicePairingClient(
      Dio(BaseOptions(baseUrl: _baseUrl(server))),
    ).pair(code: '123456', identity: first);
    await identities.markPaired(code: '123456');

    expect(pairing.deviceId, 'device-1');
    expect(pairing.deviceToken, 'token-1');
    expect(submittedPublicKey, first.publicKey);

    final stored = await db.select(db.deviceIdentities).getSingle();
    expect(stored.pairingCode, '123456');
    expect(stored.pairedAt, isNotNull);
  });
}

Future<void> _createOfflineBill(LocalBillRepository repo) async {
  await repo.createBillOffline(
    OfflineBillDraft(
      deviceId: 'device-1',
      outletId: 'outlet-1',
      staffId: 'staff-1',
      lines: [
        OfflineBillLineDraft(
          menuItemId: 'tea',
          name: 'Masala tea',
          quantity: 2,
          unitPricePaise: 5000,
          gstRateBps: 500,
        ),
      ],
      payments: [OfflinePaymentDraft(method: 'CASH', amountPaise: 10500)],
    ),
  );
}

SyncClient _syncClient(HttpServer server) {
  return SyncClient(Dio(BaseOptions(baseUrl: _baseUrl(server))));
}

String _baseUrl(HttpServer server) {
  return 'http://${InternetAddress.loopbackIPv4.address}:${server.port}';
}

Future<HttpServer> _serve(
  Future<void> Function(HttpRequest request) handler,
) async {
  for (var port = 19082; port < 19120; port++) {
    try {
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, port);
      server.listen((request) async {
        try {
          await handler(request);
        } on Object catch (error) {
          request.response.statusCode = HttpStatus.internalServerError;
          request.response.write(error.toString());
          await request.response.close();
        }
      });
      return server;
    } on SocketException {
      continue;
    }
  }

  throw StateError('no free local test port in 19082-19119');
}

Future<Map<String, Object?>> _readJson(HttpRequest request) async {
  final raw = await utf8.decoder.bind(request).join();
  return (jsonDecode(raw) as Map).cast<String, Object?>();
}

Future<void> _writeJson(
  HttpRequest request,
  int status,
  Map<String, Object?> body,
) async {
  request.response.statusCode = status;
  request.response.headers.contentType = ContentType.json;
  request.response.write(jsonEncode(body));
  await request.response.close();
}
