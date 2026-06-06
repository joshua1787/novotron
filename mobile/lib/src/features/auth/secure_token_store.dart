import 'package:flutter_secure_storage/flutter_secure_storage.dart';

abstract interface class TokenStore {
  Future<String?> readDeviceId();
  Future<String?> readDeviceToken();
  Future<String?> readStaffId();
  Future<String?> readStaffSessionToken();
  Future<String?> readUserAccessToken();
  Future<String?> readUserRefreshToken();

  Future<void> saveDeviceSession({
    required String deviceId,
    required String deviceToken,
  });

  Future<void> saveStaffSession({
    required String staffId,
    required String staffSessionToken,
  });

  Future<void> saveUserSession({
    required String accessToken,
    required String refreshToken,
  });

  Future<void> clearUserSession();
  Future<void> clearStaffSession();
  Future<void> clearAll();
}

class SecureTokenStore implements TokenStore {
  SecureTokenStore({FlutterSecureStorage? storage})
    : _storage = storage ?? const FlutterSecureStorage();

  static const _deviceIdKey = 'novotron.device_id';
  static const _deviceTokenKey = 'novotron.device_token';
  static const _staffIdKey = 'novotron.staff_id';
  static const _staffSessionTokenKey = 'novotron.staff_session_token';
  static const _userAccessTokenKey = 'novotron.user_access_token';
  static const _userRefreshTokenKey = 'novotron.user_refresh_token';

  final FlutterSecureStorage _storage;

  @override
  Future<String?> readDeviceId() => _storage.read(key: _deviceIdKey);

  @override
  Future<String?> readDeviceToken() => _storage.read(key: _deviceTokenKey);

  @override
  Future<String?> readStaffId() => _storage.read(key: _staffIdKey);

  @override
  Future<String?> readStaffSessionToken() {
    return _storage.read(key: _staffSessionTokenKey);
  }

  @override
  Future<String?> readUserAccessToken() {
    return _storage.read(key: _userAccessTokenKey);
  }

  @override
  Future<String?> readUserRefreshToken() {
    return _storage.read(key: _userRefreshTokenKey);
  }

  @override
  Future<void> saveDeviceSession({
    required String deviceId,
    required String deviceToken,
  }) async {
    await _storage.write(key: _deviceIdKey, value: deviceId);
    await _storage.write(key: _deviceTokenKey, value: deviceToken);
  }

  @override
  Future<void> saveStaffSession({
    required String staffId,
    required String staffSessionToken,
  }) async {
    await _storage.write(key: _staffIdKey, value: staffId);
    await _storage.write(key: _staffSessionTokenKey, value: staffSessionToken);
  }

  @override
  Future<void> saveUserSession({
    required String accessToken,
    required String refreshToken,
  }) async {
    await _storage.write(key: _userAccessTokenKey, value: accessToken);
    await _storage.write(key: _userRefreshTokenKey, value: refreshToken);
  }

  @override
  Future<void> clearUserSession() async {
    await _storage.delete(key: _userAccessTokenKey);
    await _storage.delete(key: _userRefreshTokenKey);
  }

  @override
  Future<void> clearStaffSession() async {
    await _storage.delete(key: _staffIdKey);
    await _storage.delete(key: _staffSessionTokenKey);
  }

  @override
  Future<void> clearAll() async {
    await _storage.delete(key: _deviceIdKey);
    await _storage.delete(key: _deviceTokenKey);
    await clearStaffSession();
    await clearUserSession();
  }
}

class MemoryTokenStore implements TokenStore {
  final Map<String, String> _values = {};

  @override
  Future<String?> readDeviceId() async => _values['device_id'];

  @override
  Future<String?> readDeviceToken() async => _values['device_token'];

  @override
  Future<String?> readStaffId() async => _values['staff_id'];

  @override
  Future<String?> readStaffSessionToken() async {
    return _values['staff_session_token'];
  }

  @override
  Future<String?> readUserAccessToken() async => _values['user_access_token'];

  @override
  Future<String?> readUserRefreshToken() async => _values['user_refresh_token'];

  @override
  Future<void> saveDeviceSession({
    required String deviceId,
    required String deviceToken,
  }) async {
    _values['device_id'] = deviceId;
    _values['device_token'] = deviceToken;
  }

  @override
  Future<void> saveStaffSession({
    required String staffId,
    required String staffSessionToken,
  }) async {
    _values['staff_id'] = staffId;
    _values['staff_session_token'] = staffSessionToken;
  }

  @override
  Future<void> saveUserSession({
    required String accessToken,
    required String refreshToken,
  }) async {
    _values['user_access_token'] = accessToken;
    _values['user_refresh_token'] = refreshToken;
  }

  @override
  Future<void> clearUserSession() async {
    _values.remove('user_access_token');
    _values.remove('user_refresh_token');
  }

  @override
  Future<void> clearStaffSession() async {
    _values.remove('staff_id');
    _values.remove('staff_session_token');
  }

  @override
  Future<void> clearAll() async {
    _values.clear();
  }
}
