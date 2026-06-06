import 'package:drift/drift.dart';

part 'app_database.g.dart';

class LocalBills extends Table {
  TextColumn get id => text()();
  TextColumn get deviceId => text()();
  TextColumn get outletId => text()();
  TextColumn get staffId => text().nullable()();
  TextColumn get status => text().withDefault(const Constant('OPEN'))();
  IntColumn get subtotalPaise => integer().withDefault(const Constant(0))();
  IntColumn get discountPaise => integer().withDefault(const Constant(0))();
  TextColumn get discountReason => text().nullable()();
  IntColumn get gstPaise => integer().withDefault(const Constant(0))();
  IntColumn get totalPaise => integer().withDefault(const Constant(0))();
  DateTimeColumn get paidAt => dateTime().nullable()();
  TextColumn get reversalReason => text().nullable()();
  TextColumn get reversedByStaffId => text().nullable()();
  DateTimeColumn get reversedAt => dateTime().nullable()();
  DateTimeColumn get createdAt => dateTime()();
  DateTimeColumn get updatedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

class LocalBillLines extends Table {
  TextColumn get id => text()();
  TextColumn get billId => text().references(LocalBills, #id)();
  TextColumn get menuItemId => text()();
  TextColumn get name => text()();
  IntColumn get quantity => integer()();
  IntColumn get unitPricePaise => integer()();
  IntColumn get gstRateBps => integer().withDefault(const Constant(0))();
  IntColumn get lineTotalPaise => integer()();
  DateTimeColumn get createdAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

class LocalPayments extends Table {
  TextColumn get id => text()();
  TextColumn get billId => text().references(LocalBills, #id)();
  TextColumn get method => text()();
  IntColumn get amountPaise => integer()();
  DateTimeColumn get createdAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

class ShiftSessions extends Table {
  TextColumn get id => text()();
  TextColumn get deviceId => text()();
  TextColumn get outletId => text()();
  TextColumn get staffId => text()();
  TextColumn get status => text().withDefault(const Constant('OPEN'))();
  DateTimeColumn get openedAt => dateTime()();
  DateTimeColumn get closedAt => dateTime().nullable()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

class OutboxEvents extends Table {
  TextColumn get id => text()();
  TextColumn get deviceId => text()();
  IntColumn get localSeq => integer()();
  TextColumn get eventType => text()();
  TextColumn get aggregateType => text()();
  TextColumn get aggregateId => text()();
  TextColumn get payloadJson => text()();
  TextColumn get status => text().withDefault(const Constant('PENDING'))();
  IntColumn get attempts => integer().withDefault(const Constant(0))();
  DateTimeColumn get createdAt => dateTime()();
  DateTimeColumn get lastAttemptAt => dateTime().nullable()();

  @override
  Set<Column<Object>> get primaryKey => {id};

  @override
  List<Set<Column<Object>>> get uniqueKeys => [
    {deviceId, localSeq},
  ];
}

class ServerEvents extends Table {
  IntColumn get serverSeq => integer()();
  TextColumn get eventId => text()();
  TextColumn get deviceId => text()();
  TextColumn get eventType => text()();
  TextColumn get payloadJson => text()();
  DateTimeColumn get receivedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {serverSeq};
}

class SyncCursors extends Table {
  TextColumn get scope => text()();
  IntColumn get nextCursor => integer().withDefault(const Constant(0))();
  DateTimeColumn get updatedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {scope};
}

class DeviceIdentities extends Table {
  TextColumn get id => text()();
  TextColumn get publicKey => text()();
  TextColumn get privateKey => text()();
  TextColumn get pairingCode => text().nullable()();
  DateTimeColumn get pairedAt => dateTime().nullable()();
  DateTimeColumn get createdAt => dateTime()();
  DateTimeColumn get updatedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

class SyncStates extends Table {
  TextColumn get id => text()();
  TextColumn get status => text()();
  TextColumn get blockedReason => text().nullable()();
  TextColumn get message => text().nullable()();
  DateTimeColumn get updatedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {id};
}

@DriftDatabase(
  tables: [
    LocalBills,
    LocalBillLines,
    LocalPayments,
    ShiftSessions,
    OutboxEvents,
    ServerEvents,
    SyncCursors,
    DeviceIdentities,
    SyncStates,
  ],
)
class AppDatabase extends _$AppDatabase {
  AppDatabase(super.executor);

  @override
  int get schemaVersion => 3;

  @override
  MigrationStrategy get migration => MigrationStrategy(
    onCreate: (m) => m.createAll(),
    onUpgrade: (m, from, to) async {
      if (from < 2) {
        await m.createTable(serverEvents);
        await m.createTable(syncCursors);
        await m.createTable(deviceIdentities);
        await m.createTable(syncStates);
      }
      if (from < 3) {
        await m.addColumn(localBills, localBills.discountPaise);
        await m.addColumn(localBills, localBills.discountReason);
        await m.addColumn(localBills, localBills.paidAt);
        await m.addColumn(localBills, localBills.reversalReason);
        await m.addColumn(localBills, localBills.reversedByStaffId);
        await m.addColumn(localBills, localBills.reversedAt);
      }
    },
    beforeOpen: (details) async {
      await customStatement('PRAGMA foreign_keys = ON');
    },
  );

  Future<int> nextLocalSeq(String deviceId) async {
    final row = await customSelect(
      'SELECT COALESCE(MAX(local_seq), 0) + 1 AS next_seq '
      'FROM outbox_events WHERE device_id = ?',
      variables: [Variable.withString(deviceId)],
      readsFrom: {outboxEvents},
    ).getSingle();

    return row.read<int>('next_seq');
  }
}
