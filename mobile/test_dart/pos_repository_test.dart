import 'package:drift/native.dart';
import 'package:novotron_mobile/src/data/local/app_database.dart';
import 'package:novotron_mobile/src/features/pos/local_bill_repository.dart';
import 'package:novotron_mobile/src/features/pos/pos_domain.dart';
import 'package:test/test.dart';

void main() {
  test('rings up offline bills with canonical billing events', () async {
    final db = AppDatabase(NativeDatabase.memory());
    addTearDown(db.close);
    final repo = LocalBillRepository(db);

    final firstBill = await repo.openBillOffline(
      deviceId: 'device-1',
      outletId: 'outlet-1',
      staffId: 'cashier-1',
    );
    await repo.addLineOffline(
      billId: firstBill,
      deviceId: 'device-1',
      item: demoCatalog.first,
    );
    await repo.addLineOffline(
      billId: firstBill,
      deviceId: 'device-1',
      item: demoCatalog[2],
    );
    await repo.applyDiscountOffline(
      billId: firstBill,
      deviceId: 'device-1',
      staffRole: StaffRole.cashier,
      discountPaise: 1000,
      reason: 'regular guest',
    );
    final first = await repo.getBill(firstBill);
    await repo.takePaymentOffline(
      billId: firstBill,
      deviceId: 'device-1',
      method: PaymentMethod.upi,
      amountPaise: first.bill.totalPaise,
    );

    final secondBill = await repo.openBillOffline(
      deviceId: 'device-1',
      outletId: 'outlet-1',
      staffId: 'waiter-1',
    );
    await repo.addLineOffline(
      billId: secondBill,
      deviceId: 'device-1',
      item: demoCatalog[4],
    );
    await expectLater(
      repo.applyDiscountOffline(
        billId: secondBill,
        deviceId: 'device-1',
        staffRole: StaffRole.waiter,
        discountPaise: 2000,
        reason: 'manual override',
      ),
      throwsStateError,
    );

    final thirdBill = await repo.openBillOffline(
      deviceId: 'device-1',
      outletId: 'outlet-1',
      staffId: 'cashier-1',
    );
    await repo.addLineOffline(
      billId: thirdBill,
      deviceId: 'device-1',
      item: demoCatalog[5],
    );
    await repo.cancelBillOffline(
      billId: thirdBill,
      deviceId: 'device-1',
      reason: 'guest changed order',
    );

    final bills = await db.select(db.localBills).get();
    expect(bills, hasLength(3));
    expect(bills.where((bill) => bill.status == 'PAID'), hasLength(1));
    expect(bills.where((bill) => bill.status == 'CANCELLED'), hasLength(1));

    final outbox = await db.select(db.outboxEvents).get();
    expect(outbox.map((event) => event.eventType), contains(billOpenedEvent));
    expect(outbox.map((event) => event.eventType), contains(lineAddedEvent));
    expect(
      outbox.map((event) => event.eventType),
      contains(discountAppliedEvent),
    );
    expect(outbox.map((event) => event.eventType), contains(paymentTakenEvent));
    expect(
      outbox.map((event) => event.eventType),
      contains(billCancelledEvent),
    );
    expect(
      outbox.map((event) => event.localSeq),
      List.generate(outbox.length, (i) => i + 1),
    );
  });

  test(
    'paid bill reversal requires manager PIN gate and emits evidence event',
    () async {
      final db = AppDatabase(NativeDatabase.memory());
      addTearDown(db.close);
      final repo = LocalBillRepository(db);

      final billId = await repo.createBillOffline(
        OfflineBillDraft(
          deviceId: 'device-1',
          outletId: 'outlet-1',
          staffId: 'cashier-1',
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

      await expectLater(
        repo.reversePaidBillOffline(
          billId: billId,
          deviceId: 'device-1',
          managerStaffId: 'manager-1',
          managerPinVerified: false,
          reason: 'wrong tender',
        ),
        throwsStateError,
      );

      await repo.reversePaidBillOffline(
        billId: billId,
        deviceId: 'device-1',
        managerStaffId: 'manager-1',
        managerPinVerified: true,
        reason: 'wrong tender',
      );

      final bill = await db.select(db.localBills).getSingle();
      expect(bill.status, 'REVERSED');
      expect(bill.reversalReason, 'wrong tender');
      expect(bill.reversedByStaffId, 'manager-1');

      final outbox = await db.select(db.outboxEvents).get();
      expect(
        outbox.map((event) => event.eventType),
        contains(billReversedEvent),
      );
    },
  );
}
