import 'package:drift/drift.dart';

part 'app_database.g.dart';

class LocalBills extends Table {
  TextColumn get id => text()();
  TextColumn get deviceId => text()();
  TextColumn get outletId => text()();
  TextColumn get staffId => text().nullable()();
  TextColumn get status => text().withDefault(const Constant('OPEN'))();
  IntColumn get subtotalPaise => integer().withDefault(const Constant(0))();
  IntColumn get gstPaise => integer().withDefault(const Constant(0))();
  IntColumn get totalPaise => integer().withDefault(const Constant(0))();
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

@DriftDatabase(
  tables: [
    LocalBills,
    LocalBillLines,
    LocalPayments,
    ShiftSessions,
    OutboxEvents,
  ],
)
class AppDatabase extends _$AppDatabase {
  AppDatabase(super.executor);

  @override
  int get schemaVersion => 1;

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
