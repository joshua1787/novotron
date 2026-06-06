import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'config/app_config.dart';
import 'data/local/app_database.dart';
import 'data/local/database_factory.dart';
import 'features/auth/secure_token_store.dart';
import 'features/auth/staff_auth_client.dart';
import 'features/auth/user_auth_client.dart';
import 'features/manager/manager_api_client.dart';
import 'features/owner/owner_api_client.dart';
import 'features/pos/local_bill_repository.dart';
import 'features/sync/device_identity.dart';
import 'features/sync/sync_client.dart';

final appDatabaseProvider = Provider<AppDatabase>((ref) {
  final db = openAppDatabase();
  ref.onDispose(db.close);
  return db;
});

final tokenStoreProvider = Provider<TokenStore>((ref) {
  return SecureTokenStore();
});

final deviceIdentityRepositoryProvider = Provider<DeviceIdentityRepository>((
  ref,
) {
  return DeviceIdentityRepository(ref.watch(appDatabaseProvider));
});

final devicePairingClientProvider = Provider<DevicePairingClient>((ref) {
  return DevicePairingClient(ref.watch(dioProvider));
});

final staffAuthClientProvider = Provider<StaffAuthClient>((ref) {
  return StaffAuthClient(ref.watch(dioProvider));
});

final userAuthClientProvider = Provider<UserAuthClient>((ref) {
  return UserAuthClient(ref.watch(dioProvider));
});

final ownerApiClientProvider = Provider<OwnerApiClient>((ref) {
  final dio = ref.watch(dioProvider);
  final tokens = ref.watch(tokenStoreProvider);
  return OwnerApiClient(dio, tokenProvider: tokens.readUserAccessToken);
});

final managerApiClientProvider = Provider<ManagerApiClient>((ref) {
  final dio = ref.watch(dioProvider);
  final tokens = ref.watch(tokenStoreProvider);
  return ManagerApiClient(dio, tokenProvider: tokens.readUserAccessToken);
});

final localBillRepositoryProvider = Provider<LocalBillRepository>((ref) {
  return LocalBillRepository(ref.watch(appDatabaseProvider));
});

final syncClientProvider = Provider<SyncClient>((ref) {
  final dio = ref.watch(dioProvider);
  final tokens = ref.watch(tokenStoreProvider);
  return SyncClient(dio, tokenProvider: tokens.readDeviceToken);
});
