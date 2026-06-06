import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:novotron_mobile/src/features/manager/manager_api_client.dart';
import 'package:novotron_mobile/src/features/owner/owner_api_client.dart';
import 'package:test/test.dart';

void main() {
  test(
    'owner client renders digest, evidence, and review follow-up flow',
    () async {
      final seen = <String>[];
      late HttpServer server;
      server = await _serve((request) async {
        seen.add('${request.method} ${request.uri.path}');
        expect(
          request.headers.value(HttpHeaders.authorizationHeader),
          'Bearer user-token',
        );

        if (request.method == 'GET' && request.uri.path == '/v1/digest') {
          expect(request.uri.queryParameters['date'], '2026-06-06');
          await _writeJson(request, HttpStatus.ok, {
            'outlet_name': 'Koramangala',
            'business_date': '2026-06-06',
            'net_sales': 120000,
            'bills_count': 32,
            'payment_mix': {'UPI': 90000, 'CASH': 30000},
            'discount_value': 7000,
            'cancellation_value': 5000,
            'post_payment_edits': 2,
            'total_value_at_risk': 12000,
            'alerts': [
              {
                'alert_id': 'alert-1',
                'title': 'Post-payment edit',
                'severity': 'HIGH',
                'value_at_risk': 12000,
                'short_reason': 'Two bills changed after payment.',
                'deep_link': '/alerts/alert-1',
              },
            ],
          });
          return;
        }

        if (request.method == 'GET' && request.uri.path == '/v1/alerts') {
          expect(request.uri.queryParameters['outlet_id'], 'outlet-1');
          await _writeJson(request, HttpStatus.ok, {
            'limit': 50,
            'alerts': [_alertSummary()],
          });
          return;
        }

        if (request.method == 'GET' &&
            request.uri.path == '/v1/alerts/alert-1') {
          await _writeJson(request, HttpStatus.ok, {
            ..._alertSummary(),
            'evidence_events': [
              {
                'event_id': 'event-1',
                'outlet_id': 'outlet-1',
                'device_id': 'device-1',
                'bill_id': 'bill-1',
                'local_seq': 7,
                'server_seq': 44,
                'client_ts': '2026-06-06T10:00:00Z',
                'server_seq_ts': '2026-06-06T10:00:01Z',
                'type': 'BILL.POST_PAYMENT_EDITED',
                'schema_version': 1,
                'payload': {'value_before': 12000, 'value_after': 8000},
              },
            ],
          });
          return;
        }

        if (request.method == 'POST' &&
            request.uri.path == '/v1/alerts/alert-1/review') {
          final body = await _readJson(request);
          expect(body['decision'], 'needs_followup');
          expect(body['note'], 'Manager to verify cash drawer');
          expect(body['task'], {
            'assignee_staff_id': 'staff-1',
            'title': 'Follow up alert',
            'detail': 'Manager to verify cash drawer',
          });
          await _writeJson(request, HttpStatus.ok, {
            'alert': {..._alertSummary(), 'status': 'NEEDS_FOLLOWUP'},
            'task': {
              'id': 'task-1',
              'outlet_id': 'outlet-1',
              'alert_id': 'alert-1',
              'assignee_staff_id': 'staff-1',
              'title': 'Follow up alert',
              'detail': 'Manager to verify cash drawer',
              'status': 'OPEN',
              'created_at': '2026-06-06T11:00:00Z',
            },
          });
          return;
        }

        await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
      });
      addTearDown(() => server.close(force: true));

      final client = OwnerApiClient(
        Dio(BaseOptions(baseUrl: _baseUrl(server))),
        tokenProvider: () async => 'user-token',
      );

      final digest = await client.getDigest(date: '2026-06-06');
      expect(digest.outletName, 'Koramangala');
      expect(digest.netSales, 120000);
      expect(digest.paymentMix, {'UPI': 90000, 'CASH': 30000});
      expect(digest.alerts.single.alertId, 'alert-1');

      final feed = await client.listAlerts(
        date: '2026-06-06',
        outletId: 'outlet-1',
      );
      expect(
        feed.alerts.single.summaryText,
        'Two bills changed after payment.',
      );
      expect(feed.alerts.single.numbers.counts['edited_bills'], 2);

      final detail = await client.getAlert('alert-1');
      expect(detail.evidenceEvents.single.type, 'BILL.POST_PAYMENT_EDITED');
      expect(detail.evidenceEvents.single.serverSeq, 44);

      final reviewed = await client.reviewAlert(
        alertId: 'alert-1',
        decision: 'needs_followup',
        note: 'Manager to verify cash drawer',
        assigneeStaffId: 'staff-1',
      );
      expect(reviewed.alert.status, 'NEEDS_FOLLOWUP');
      expect(reviewed.taskId, 'task-1');
      expect(seen, contains('POST /v1/alerts/alert-1/review'));
    },
  );

  test(
    'manager client lists, creates, uploads, and transitions tasks',
    () async {
      final uploadBytes = <int>[];
      late HttpServer server;
      server = await _serve((request) async {
        if (request.uri.path.startsWith('/v1/')) {
          expect(
            request.headers.value(HttpHeaders.authorizationHeader),
            'Bearer user-token',
          );
        }

        if (request.method == 'GET' && request.uri.path == '/v1/tasks') {
          expect(request.uri.queryParameters['status'], 'OPEN');
          await _writeJson(request, HttpStatus.ok, {
            'limit': 100,
            'tasks': [_task('task-1', 'OPEN')],
          });
          return;
        }

        if (request.method == 'POST' && request.uri.path == '/v1/tasks') {
          final body = await _readJson(request);
          expect(body['attachment'], {
            'filename': 'cash.jpg',
            'content_type': 'image/jpeg',
          });
          await _writeJson(request, HttpStatus.created, {
            'task': _task('task-2', 'OPEN'),
            'upload': {
              'url': '${_baseUrl(server)}/upload/task-2',
              'expires_at': '2026-06-06T12:00:00Z',
              'headers': {'content-type': 'image/jpeg'},
            },
          });
          return;
        }

        if (request.method == 'PUT' && request.uri.path == '/upload/task-2') {
          uploadBytes.addAll(
            await request.fold<List<int>>(
              <int>[],
              (previous, chunk) => previous..addAll(chunk),
            ),
          );
          request.response.statusCode = HttpStatus.ok;
          await request.response.close();
          return;
        }

        if (request.method == 'POST' &&
            request.uri.path == '/v1/tasks/task-2/complete') {
          await _writeJson(request, HttpStatus.ok, _task('task-2', 'DONE'));
          return;
        }

        if (request.method == 'POST' &&
            request.uri.path == '/v1/tasks/task-2/cancel') {
          await _writeJson(
            request,
            HttpStatus.ok,
            _task('task-2', 'CANCELLED'),
          );
          return;
        }

        await _writeJson(request, HttpStatus.notFound, {'error': 'not found'});
      });
      addTearDown(() => server.close(force: true));

      final client = ManagerApiClient(
        Dio(BaseOptions(baseUrl: _baseUrl(server))),
        tokenProvider: () async => 'user-token',
      );

      final listed = await client.listTasks(
        outletId: 'outlet-1',
        status: 'OPEN',
      );
      expect(listed.tasks.single.id, 'task-1');

      final created = await client.createTaskWithAttachment(
        outletId: 'outlet-1',
        assigneeStaffId: 'staff-1',
        title: 'Verify cash drawer',
        detail: 'Attach drawer photo.',
        filename: 'cash.jpg',
        contentType: 'image/jpeg',
      );
      expect(created.task.id, 'task-2');
      expect(created.upload, isNotNull);

      await client.uploadAttachment(upload: created.upload!, bytes: [1, 2, 3]);
      expect(uploadBytes, [1, 2, 3]);

      final completed = await client.completeTask('task-2');
      expect(completed.status, 'DONE');

      final cancelled = await client.cancelTask('task-2');
      expect(cancelled.status, 'CANCELLED');
    },
  );
}

Map<String, Object?> _alertSummary() {
  return {
    'id': 'alert-1',
    'outlet_id': 'outlet-1',
    'rule_key': 'post_payment_edit',
    'severity': 'HIGH',
    'staff_id': 'staff-1',
    'shift_session_id': 'shift-1',
    'summary_text': 'Two bills changed after payment.',
    'evidence': {'value_at_risk': 12000},
    'numbers': {
      'counts': {'edited_bills': 2},
      'baseline': {'usual_edits': 0.2},
    },
    'status': 'NEW',
    'visibility': 'VISIBLE',
    'created_at': '2026-06-06T10:00:00Z',
  };
}

Map<String, Object?> _task(String id, String status) {
  return {
    'id': id,
    'outlet_id': 'outlet-1',
    'alert_id': 'alert-1',
    'assignee_staff_id': 'staff-1',
    'title': 'Verify cash drawer',
    'detail': 'Attach drawer photo.',
    'status': status,
    'created_at': '2026-06-06T11:00:00Z',
    if (status == 'DONE') 'completed_at': '2026-06-06T11:30:00Z',
    'attachment': {
      'object_key': 'orgs/org-1/outlets/outlet-1/tasks/$id/cash.jpg',
      'filename': 'cash.jpg',
      'content_type': 'image/jpeg',
    },
  };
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
