import 'dart:convert';

import 'package:drift/drift.dart';
import 'package:uuid/uuid.dart';

import '../../data/local/app_database.dart';

class OfflineBillDraft {
  OfflineBillDraft({
    required this.deviceId,
    required this.outletId,
    required this.lines,
    required this.payments,
    this.staffId,
  });

  final String deviceId;
  final String outletId;
  final String? staffId;
  final List<OfflineBillLineDraft> lines;
  final List<OfflinePaymentDraft> payments;
}

class OfflineBillLineDraft {
  OfflineBillLineDraft({
    required this.menuItemId,
    required this.name,
    required this.quantity,
    required this.unitPricePaise,
    required this.gstRateBps,
  });

  final String menuItemId;
  final String name;
  final int quantity;
  final int unitPricePaise;
  final int gstRateBps;

  int get subtotalPaise => quantity * unitPricePaise;

  int get gstPaise => (subtotalPaise * gstRateBps / 10000).round();

  int get totalPaise => subtotalPaise + gstPaise;
}

class OfflinePaymentDraft {
  OfflinePaymentDraft({
    required this.method,
    required this.amountPaise,
  });

  final String method;
  final int amountPaise;
}

class LocalBillRepository {
  LocalBillRepository(this._db, {Uuid? uuid}) : _uuid = uuid ?? const Uuid();

  final AppDatabase _db;
  final Uuid _uuid;

  Future<String> createBillOffline(OfflineBillDraft draft) {
    return _db.transaction(() async {
      final billId = _uuid.v7();
      final now = DateTime.now().toUtc();
      final subtotal = draft.lines.fold<int>(
        0,
        (total, line) => total + line.subtotalPaise,
      );
      final gst = draft.lines.fold<int>(
        0,
        (total, line) => total + line.gstPaise,
      );
      final total = subtotal + gst;

      await _db.into(_db.localBills).insert(
            LocalBillsCompanion.insert(
              id: billId,
              deviceId: draft.deviceId,
              outletId: draft.outletId,
              staffId: Value(draft.staffId),
              status: const Value('PAID'),
              subtotalPaise: Value(subtotal),
              gstPaise: Value(gst),
              totalPaise: Value(total),
              createdAt: now,
              updatedAt: now,
            ),
          );

      for (final line in draft.lines) {
        await _db.into(_db.localBillLines).insert(
              LocalBillLinesCompanion.insert(
                id: _uuid.v7(),
                billId: billId,
                menuItemId: line.menuItemId,
                name: line.name,
                quantity: line.quantity,
                unitPricePaise: line.unitPricePaise,
                gstRateBps: Value(line.gstRateBps),
                lineTotalPaise: line.totalPaise,
                createdAt: now,
              ),
            );
      }

      for (final payment in draft.payments) {
        await _db.into(_db.localPayments).insert(
              LocalPaymentsCompanion.insert(
                id: _uuid.v7(),
                billId: billId,
                method: payment.method,
                amountPaise: payment.amountPaise,
                createdAt: now,
              ),
            );
      }

      await appendOutboxEvent(
        deviceId: draft.deviceId,
        eventType: 'bill.created',
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': draft.outletId,
          'staff_id': draft.staffId,
          'status': 'PAID',
          'subtotal_paise': subtotal,
          'gst_paise': gst,
          'total_paise': total,
          'lines': draft.lines
              .map(
                (line) => {
                  'menu_item_id': line.menuItemId,
                  'name': line.name,
                  'quantity': line.quantity,
                  'unit_price_paise': line.unitPricePaise,
                  'gst_rate_bps': line.gstRateBps,
                  'line_total_paise': line.totalPaise,
                },
              )
              .toList(growable: false),
          'payments': draft.payments
              .map(
                (payment) => {
                  'method': payment.method,
                  'amount_paise': payment.amountPaise,
                },
              )
              .toList(growable: false),
          'created_at': now.toIso8601String(),
        },
        now: now,
      );

      return billId;
    });
  }

  Future<void> appendOutboxEvent({
    required String deviceId,
    required String eventType,
    required String aggregateType,
    required String aggregateId,
    required Map<String, Object?> payload,
    DateTime? now,
  }) async {
    final createdAt = now ?? DateTime.now().toUtc();
    final nextSeq = await _db.nextLocalSeq(deviceId);

    await _db.into(_db.outboxEvents).insert(
          OutboxEventsCompanion.insert(
            id: _uuid.v7(),
            deviceId: deviceId,
            localSeq: nextSeq,
            eventType: eventType,
            aggregateType: aggregateType,
            aggregateId: aggregateId,
            payloadJson: jsonEncode(payload),
            createdAt: createdAt,
          ),
        );
  }
}
