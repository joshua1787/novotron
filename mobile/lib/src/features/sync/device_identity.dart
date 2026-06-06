import 'dart:convert';

import 'package:cryptography/cryptography.dart';
import 'package:dio/dio.dart';
import 'package:drift/drift.dart';

import '../../data/local/app_database.dart';

class DeviceIdentitySnapshot {
  const DeviceIdentitySnapshot({
    required this.id,
    required this.publicKey,
    required this.privateKey,
    required this.createdAt,
    required this.updatedAt,
    this.pairingCode,
    this.pairedAt,
  });

  final String id;
  final String publicKey;
  final String privateKey;
  final String? pairingCode;
  final DateTime? pairedAt;
  final DateTime createdAt;
  final DateTime updatedAt;
}

class DevicePairingResult {
  const DevicePairingResult({
    required this.deviceId,
    required this.deviceToken,
    required this.expiresIn,
  });

  final String deviceId;
  final String deviceToken;
  final int expiresIn;
}

class DeviceIdentityRepository {
  DeviceIdentityRepository(this._db, {Ed25519? algorithm})
    : _algorithm = algorithm ?? Ed25519();

  static const defaultIdentityId = 'default';

  final AppDatabase _db;
  final Ed25519 _algorithm;

  Future<DeviceIdentitySnapshot> loadOrCreate({
    String id = defaultIdentityId,
  }) async {
    final existing = await (_db.select(
      _db.deviceIdentities,
    )..where((identity) => identity.id.equals(id))).getSingleOrNull();
    if (existing != null) {
      return _snapshot(existing);
    }

    final keyPair = await _algorithm.newKeyPair();
    final privateKeyBytes = await keyPair.extractPrivateKeyBytes();
    final publicKey = await keyPair.extractPublicKey();
    final now = DateTime.now().toUtc();

    await _db
        .into(_db.deviceIdentities)
        .insert(
          DeviceIdentitiesCompanion.insert(
            id: id,
            publicKey: base64Encode(publicKey.bytes),
            privateKey: base64Encode(privateKeyBytes),
            createdAt: now,
            updatedAt: now,
          ),
        );

    final created = await (_db.select(
      _db.deviceIdentities,
    )..where((identity) => identity.id.equals(id))).getSingle();
    return _snapshot(created);
  }

  Future<void> markPaired({
    required String code,
    String id = defaultIdentityId,
  }) async {
    final now = DateTime.now().toUtc();
    await (_db.update(
      _db.deviceIdentities,
    )..where((identity) => identity.id.equals(id))).write(
      DeviceIdentitiesCompanion(
        pairingCode: Value(code),
        pairedAt: Value(now),
        updatedAt: Value(now),
      ),
    );
  }

  DeviceIdentitySnapshot _snapshot(DeviceIdentity identity) {
    return DeviceIdentitySnapshot(
      id: identity.id,
      publicKey: identity.publicKey,
      privateKey: identity.privateKey,
      pairingCode: identity.pairingCode,
      pairedAt: identity.pairedAt,
      createdAt: identity.createdAt,
      updatedAt: identity.updatedAt,
    );
  }
}

class DevicePairingClient {
  DevicePairingClient(this._dio);

  factory DevicePairingClient.withBaseUrl(String apiBaseUrl) {
    return DevicePairingClient(Dio(BaseOptions(baseUrl: apiBaseUrl)));
  }

  final Dio _dio;

  Future<DevicePairingResult> pair({
    required String code,
    required DeviceIdentitySnapshot identity,
  }) async {
    final response = await _dio.post<Map<String, dynamic>>(
      '/v1/devices/pair',
      data: {'code': code, 'public_key': identity.publicKey},
    );
    final data = response.data ?? <String, dynamic>{};

    return DevicePairingResult(
      deviceId: data['device_id'] as String,
      deviceToken: data['device_token'] as String,
      expiresIn: data['expires_in'] as int,
    );
  }
}
