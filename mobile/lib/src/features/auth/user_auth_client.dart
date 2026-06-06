import 'package:dio/dio.dart';

class UserTokenPair {
  const UserTokenPair({
    required this.accessToken,
    required this.refreshToken,
    required this.expiresIn,
  });

  factory UserTokenPair.fromJson(Map<String, Object?> json) {
    return UserTokenPair(
      accessToken: json['access_token'] as String,
      refreshToken: json['refresh_token'] as String,
      expiresIn: json['expires_in'] as int,
    );
  }

  final String accessToken;
  final String refreshToken;
  final int expiresIn;
}

class UserAuthClient {
  UserAuthClient(this._dio);

  final Dio _dio;

  Future<UserTokenPair> login({
    required String email,
    required String password,
  }) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/auth/login',
      data: {'email': email, 'password': password},
    );

    return UserTokenPair.fromJson(response.data ?? <String, Object?>{});
  }
}
