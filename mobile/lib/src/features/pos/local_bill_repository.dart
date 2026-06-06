import 'dart:convert';

import 'package:drift/drift.dart';
import 'package:uuid/uuid.dart';

import '../../data/local/app_database.dart';
import 'pos_domain.dart';

const billOpenedEvent = 'BILL_OPENED';
const lineAddedEvent = 'LINE_ADDED';
const discountAppliedEvent = 'DISCOUNT_APPLIED';
const paymentTakenEvent = 'PAYMENT_TAKEN';
const billCancelledEvent = 'BILL_CANCELLED';
const billReversedEvent = 'BILL_REVERSED';

class OfflineBillDraft {
  OfflineBillDraft({
    required this.deviceId,
    required this.outletId,
    required this.lines,
    required this.payments,
    this.staffId,
    this.discountPaise = 0,
    this.discountReason,
  });

  final String deviceId;
  final String outletId;
  final String? staffId;
  final List<OfflineBillLineDraft> lines;
  final List<OfflinePaymentDraft> payments;
  final int discountPaise;
  final String? discountReason;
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

  PosCartLine toCartLine() {
    return PosCartLine(
      item: PosCatalogItem(
        id: menuItemId,
        category: 'Imported',
        name: name,
        pricePaise: unitPricePaise,
        gstRateBps: gstRateBps,
      ),
      quantity: quantity,
    );
  }
}

class OfflinePaymentDraft {
  OfflinePaymentDraft({required this.method, required this.amountPaise});

  final String method;
  final int amountPaise;
}

class LocalBillSnapshot {
  const LocalBillSnapshot({
    required this.bill,
    required this.lines,
    required this.payments,
  });

  final LocalBill bill;
  final List<LocalBillLine> lines;
  final List<LocalPayment> payments;
}

class LocalBillRepository {
  LocalBillRepository(this._db, {Uuid? uuid}) : _uuid = uuid ?? const Uuid();

  final AppDatabase _db;
  final Uuid _uuid;
  final LocalDiscountPolicy _discountPolicy = const LocalDiscountPolicy();

  Future<String> openBillOffline({
    required String deviceId,
    required String outletId,
    String? staffId,
  }) {
    return _db.transaction(() async {
      final billId = _uuid.v7();
      final now = DateTime.now().toUtc();
      await _insertOpenBill(
        billId: billId,
        deviceId: deviceId,
        outletId: outletId,
        staffId: staffId,
        now: now,
      );
      return billId;
    });
  }

  Future<void> addLineOffline({
    required String billId,
    required String deviceId,
    required PosCatalogItem item,
    int quantityDelta = 1,
  }) {
    return _db.transaction(() async {
      if (quantityDelta == 0) {
        return;
      }
      final now = DateTime.now().toUtc();
      final bill = await _requireBill(billId);
      final existing =
          await (_db.select(_db.localBillLines)..where(
                (line) =>
                    line.billId.equals(billId) &
                    line.menuItemId.equals(item.id),
              ))
              .getSingleOrNull();
      final nextQuantity = (existing?.quantity ?? 0) + quantityDelta;
      if (nextQuantity <= 0) {
        if (existing != null) {
          await (_db.delete(
            _db.localBillLines,
          )..where((line) => line.id.equals(existing.id))).go();
        }
      } else if (existing == null) {
        await _db
            .into(_db.localBillLines)
            .insert(
              LocalBillLinesCompanion.insert(
                id: _uuid.v7(),
                billId: billId,
                menuItemId: item.id,
                name: item.name,
                quantity: nextQuantity,
                unitPricePaise: item.pricePaise,
                gstRateBps: Value(item.gstRateBps),
                lineTotalPaise: _lineTotal(
                  item.pricePaise,
                  nextQuantity,
                  item.gstRateBps,
                ),
                createdAt: now,
              ),
            );
      } else {
        await (_db.update(
          _db.localBillLines,
        )..where((line) => line.id.equals(existing.id))).write(
          LocalBillLinesCompanion(
            quantity: Value(nextQuantity),
            lineTotalPaise: Value(
              _lineTotal(item.pricePaise, nextQuantity, item.gstRateBps),
            ),
          ),
        );
      }

      await _recalculateBill(billId, now: now);
      await appendOutboxEvent(
        deviceId: deviceId,
        eventType: lineAddedEvent,
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': bill.outletId,
          'staff_id': bill.staffId,
          'menu_item_id': item.id,
          'name': item.name,
          'quantity_delta': quantityDelta,
          'current_quantity': nextQuantity < 0 ? 0 : nextQuantity,
          'unit_price_paise': item.pricePaise,
          'gst_rate_bps': item.gstRateBps,
          'occurred_at': now.toIso8601String(),
        },
        now: now,
      );
    });
  }

  Future<void> applyDiscountOffline({
    required String billId,
    required String deviceId,
    required StaffRole staffRole,
    required int discountPaise,
    required String reason,
  }) {
    return _db.transaction(() async {
      final now = DateTime.now().toUtc();
      final bill = await _requireBill(billId);
      final lines = await _cartLinesForBill(billId);
      final subtotal = lines.fold<int>(
        0,
        (total, line) => total + line.subtotalPaise,
      );
      final check = _discountPolicy.validate(
        role: staffRole,
        subtotalPaise: subtotal,
        discountPaise: discountPaise,
        reason: reason,
      );
      if (!check.isAllowed) {
        throw StateError(check.message ?? 'Discount is not allowed.');
      }

      await (_db.update(
        _db.localBills,
      )..where((row) => row.id.equals(billId))).write(
        LocalBillsCompanion(
          discountPaise: Value(discountPaise),
          discountReason: Value(reason.trim().isEmpty ? null : reason.trim()),
          updatedAt: Value(now),
        ),
      );
      await _recalculateBill(billId, now: now);
      await appendOutboxEvent(
        deviceId: deviceId,
        eventType: discountAppliedEvent,
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': bill.outletId,
          'staff_id': bill.staffId,
          'discount_paise': discountPaise,
          'reason': reason.trim(),
          'role': staffRole.name.toUpperCase(),
          'occurred_at': now.toIso8601String(),
        },
        now: now,
      );
    });
  }

  Future<void> takePaymentOffline({
    required String billId,
    required String deviceId,
    required PaymentMethod method,
    required int amountPaise,
  }) {
    return _db.transaction(() async {
      final now = DateTime.now().toUtc();
      final bill = await _requireBill(billId);
      await _db
          .into(_db.localPayments)
          .insert(
            LocalPaymentsCompanion.insert(
              id: _uuid.v7(),
              billId: billId,
              method: method.wireValue,
              amountPaise: amountPaise,
              createdAt: now,
            ),
          );

      final paid = await _paidTotal(billId);
      final status = paid >= bill.totalPaise ? 'PAID' : bill.status;
      await (_db.update(
        _db.localBills,
      )..where((row) => row.id.equals(billId))).write(
        LocalBillsCompanion(
          status: Value(status),
          paidAt: status == 'PAID' ? Value(now) : const Value.absent(),
          updatedAt: Value(now),
        ),
      );

      await appendOutboxEvent(
        deviceId: deviceId,
        eventType: paymentTakenEvent,
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': bill.outletId,
          'staff_id': bill.staffId,
          'method': method.wireValue,
          'amount_paise': amountPaise,
          'status': status,
          'occurred_at': now.toIso8601String(),
        },
        now: now,
      );
    });
  }

  Future<void> cancelBillOffline({
    required String billId,
    required String deviceId,
    required String reason,
  }) {
    return _db.transaction(() async {
      final now = DateTime.now().toUtc();
      final bill = await _requireBill(billId);
      if (bill.status == 'PAID') {
        throw StateError('Paid bills require a reversal.');
      }
      await (_db.update(
        _db.localBills,
      )..where((row) => row.id.equals(billId))).write(
        LocalBillsCompanion(
          status: const Value('CANCELLED'),
          reversalReason: Value(reason.trim()),
          updatedAt: Value(now),
        ),
      );
      await appendOutboxEvent(
        deviceId: deviceId,
        eventType: billCancelledEvent,
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': bill.outletId,
          'staff_id': bill.staffId,
          'reason': reason.trim(),
          'occurred_at': now.toIso8601String(),
        },
        now: now,
      );
    });
  }

  Future<void> reversePaidBillOffline({
    required String billId,
    required String deviceId,
    required String managerStaffId,
    required bool managerPinVerified,
    required String reason,
  }) {
    return _db.transaction(() async {
      if (!managerPinVerified) {
        throw StateError('Manager PIN approval is required.');
      }
      final now = DateTime.now().toUtc();
      final bill = await _requireBill(billId);
      if (bill.status != 'PAID') {
        throw StateError('Only paid bills can be reversed.');
      }
      await (_db.update(
        _db.localBills,
      )..where((row) => row.id.equals(billId))).write(
        LocalBillsCompanion(
          status: const Value('REVERSED'),
          reversalReason: Value(reason.trim()),
          reversedByStaffId: Value(managerStaffId),
          reversedAt: Value(now),
          updatedAt: Value(now),
        ),
      );
      await appendOutboxEvent(
        deviceId: deviceId,
        eventType: billReversedEvent,
        aggregateType: 'bill',
        aggregateId: billId,
        payload: {
          'bill_id': billId,
          'outlet_id': bill.outletId,
          'staff_id': bill.staffId,
          'manager_staff_id': managerStaffId,
          'reason': reason.trim(),
          'original_paid_at': bill.paidAt?.toIso8601String(),
          'occurred_at': now.toIso8601String(),
        },
        now: now,
      );
    });
  }

  Future<String> createBillOffline(OfflineBillDraft draft) {
    return _db.transaction(() async {
      final billId = _uuid.v7();
      final now = DateTime.now().toUtc();
      await _insertOpenBill(
        billId: billId,
        deviceId: draft.deviceId,
        outletId: draft.outletId,
        staffId: draft.staffId,
        now: now,
      );

      for (final line in draft.lines) {
        await _insertDraftLine(
          billId: billId,
          deviceId: draft.deviceId,
          outletId: draft.outletId,
          staffId: draft.staffId,
          line: line,
          now: now,
        );
      }

      if (draft.discountPaise > 0) {
        await (_db.update(
          _db.localBills,
        )..where((row) => row.id.equals(billId))).write(
          LocalBillsCompanion(
            discountPaise: Value(draft.discountPaise),
            discountReason: Value(draft.discountReason),
            updatedAt: Value(now),
          ),
        );
        await appendOutboxEvent(
          deviceId: draft.deviceId,
          eventType: discountAppliedEvent,
          aggregateType: 'bill',
          aggregateId: billId,
          payload: {
            'bill_id': billId,
            'outlet_id': draft.outletId,
            'staff_id': draft.staffId,
            'discount_paise': draft.discountPaise,
            'reason': draft.discountReason,
            'occurred_at': now.toIso8601String(),
          },
          now: now,
        );
      }

      await _recalculateBill(billId, now: now);
      final bill = await _requireBill(billId);
      for (final payment in draft.payments) {
        await _db
            .into(_db.localPayments)
            .insert(
              LocalPaymentsCompanion.insert(
                id: _uuid.v7(),
                billId: billId,
                method: payment.method,
                amountPaise: payment.amountPaise,
                createdAt: now,
              ),
            );
        await appendOutboxEvent(
          deviceId: draft.deviceId,
          eventType: paymentTakenEvent,
          aggregateType: 'bill',
          aggregateId: billId,
          payload: {
            'bill_id': billId,
            'outlet_id': draft.outletId,
            'staff_id': draft.staffId,
            'method': payment.method,
            'amount_paise': payment.amountPaise,
            'status': 'PAID',
            'occurred_at': now.toIso8601String(),
          },
          now: now,
        );
      }

      await (_db.update(
        _db.localBills,
      )..where((row) => row.id.equals(billId))).write(
        LocalBillsCompanion(
          status: const Value('PAID'),
          paidAt: Value(now),
          totalPaise: Value(bill.totalPaise),
          updatedAt: Value(now),
        ),
      );

      return billId;
    });
  }

  Future<LocalBillSnapshot> getBill(String billId) async {
    final bill = await _requireBill(billId);
    final lines = await (_db.select(
      _db.localBillLines,
    )..where((line) => line.billId.equals(billId))).get();
    final payments = await (_db.select(
      _db.localPayments,
    )..where((payment) => payment.billId.equals(billId))).get();
    return LocalBillSnapshot(bill: bill, lines: lines, payments: payments);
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

    await _db
        .into(_db.outboxEvents)
        .insert(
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

  Future<void> _insertOpenBill({
    required String billId,
    required String deviceId,
    required String outletId,
    required String? staffId,
    required DateTime now,
  }) async {
    await _db
        .into(_db.localBills)
        .insert(
          LocalBillsCompanion.insert(
            id: billId,
            deviceId: deviceId,
            outletId: outletId,
            staffId: Value(staffId),
            createdAt: now,
            updatedAt: now,
          ),
        );
    await appendOutboxEvent(
      deviceId: deviceId,
      eventType: billOpenedEvent,
      aggregateType: 'bill',
      aggregateId: billId,
      payload: {
        'bill_id': billId,
        'outlet_id': outletId,
        'staff_id': staffId,
        'status': 'OPEN',
        'opened_at': now.toIso8601String(),
      },
      now: now,
    );
  }

  Future<void> _insertDraftLine({
    required String billId,
    required String deviceId,
    required String outletId,
    required String? staffId,
    required OfflineBillLineDraft line,
    required DateTime now,
  }) async {
    final lineId = _uuid.v7();
    await _db
        .into(_db.localBillLines)
        .insert(
          LocalBillLinesCompanion.insert(
            id: lineId,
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
    await appendOutboxEvent(
      deviceId: deviceId,
      eventType: lineAddedEvent,
      aggregateType: 'bill',
      aggregateId: billId,
      payload: {
        'bill_id': billId,
        'outlet_id': outletId,
        'staff_id': staffId,
        'menu_item_id': line.menuItemId,
        'name': line.name,
        'quantity_delta': line.quantity,
        'current_quantity': line.quantity,
        'unit_price_paise': line.unitPricePaise,
        'gst_rate_bps': line.gstRateBps,
        'occurred_at': now.toIso8601String(),
      },
      now: now,
    );
  }

  Future<void> _recalculateBill(String billId, {required DateTime now}) async {
    final bill = await _requireBill(billId);
    final lines = await _cartLinesForBill(billId);
    final totals = calculateTotals(lines, discountPaise: bill.discountPaise);
    await (_db.update(
      _db.localBills,
    )..where((row) => row.id.equals(billId))).write(
      LocalBillsCompanion(
        subtotalPaise: Value(totals.subtotalPaise),
        discountPaise: Value(totals.discountPaise),
        gstPaise: Value(totals.gstPaise),
        totalPaise: Value(totals.totalPaise),
        updatedAt: Value(now),
      ),
    );
  }

  Future<List<PosCartLine>> _cartLinesForBill(String billId) async {
    final rows = await (_db.select(
      _db.localBillLines,
    )..where((line) => line.billId.equals(billId))).get();
    return rows
        .map(
          (row) => PosCartLine(
            item: PosCatalogItem(
              id: row.menuItemId,
              category: 'Imported',
              name: row.name,
              pricePaise: row.unitPricePaise,
              gstRateBps: row.gstRateBps,
            ),
            quantity: row.quantity,
          ),
        )
        .toList(growable: false);
  }

  Future<LocalBill> _requireBill(String billId) async {
    final bill = await (_db.select(
      _db.localBills,
    )..where((row) => row.id.equals(billId))).getSingleOrNull();
    if (bill == null) {
      throw StateError('Bill $billId does not exist.');
    }
    return bill;
  }

  Future<int> _paidTotal(String billId) async {
    final payments = await (_db.select(
      _db.localPayments,
    )..where((payment) => payment.billId.equals(billId))).get();
    return payments.fold<int>(
      0,
      (total, payment) => total + payment.amountPaise,
    );
  }

  int _lineTotal(int unitPricePaise, int quantity, int gstRateBps) {
    final subtotal = unitPricePaise * quantity;
    return subtotal + (subtotal * gstRateBps / 10000).round();
  }
}
