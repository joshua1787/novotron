import 'dart:io';

import 'package:drift/native.dart';
import 'package:novotron_mobile/src/data/local/app_database.dart';
import 'package:novotron_mobile/src/features/pos/local_bill_repository.dart';
import 'package:test/test.dart';

void main() {
  test('offline bill persists across app restart', () async {
    final tempDir = await Directory.systemTemp.createTemp('novotron-mobile-');
    addTearDown(() => tempDir.delete(recursive: true));
    final dbFile = File('${tempDir.path}/offline.sqlite');

    final firstDb = AppDatabase(NativeDatabase(dbFile));
    final firstRepo = LocalBillRepository(firstDb);

    final billId = await firstRepo.createBillOffline(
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

    await firstDb.close();

    final reopenedDb = AppDatabase(NativeDatabase(dbFile));
    addTearDown(reopenedDb.close);

    final bills = await reopenedDb.select(reopenedDb.localBills).get();
    final lines = await reopenedDb.select(reopenedDb.localBillLines).get();
    final payments = await reopenedDb.select(reopenedDb.localPayments).get();
    final outbox = await reopenedDb.select(reopenedDb.outboxEvents).get();

    expect(bills, hasLength(1));
    expect(bills.single.id, billId);
    expect(bills.single.totalPaise, 10500);
    expect(lines.single.billId, billId);
    expect(payments.single.amountPaise, 10500);
    expect(outbox.map((event) => event.eventType), [
      billOpenedEvent,
      lineAddedEvent,
      paymentTakenEvent,
    ]);
    expect(outbox.map((event) => event.localSeq), [1, 2, 3]);
    expect(outbox.every((event) => event.status == 'PENDING'), isTrue);
  });
}
