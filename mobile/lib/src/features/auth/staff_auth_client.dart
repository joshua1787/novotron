import 'package:dio/dio.dart';

class StaffClockInResult {
  const StaffClockInResult({
    required this.staffId,
    required this.staffSessionToken,
    required this.expiresIn,
  });

  factory StaffClockInResult.fromJson(Map<String, Object?> json) {
    return StaffClockInResult(
      staffId: json['staff_id'] as String,
      staffSessionToken: json['staff_session_token'] as String,
      expiresIn: json['expires_in'] as int,
    );
  }

  final String staffId;
  final String staffSessionToken;
  final int expiresIn;
}

class StaffAuthClient {
  StaffAuthClient(this._dio);

  final Dio _dio;

  Future<StaffClockInResult> clockIn({
    required String deviceToken,
    required String staffId,
    required String pin,
  }) async {
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/staff/clock-in',
      data: {'staff_id': staffId, 'pin': pin},
      options: Options(headers: {'Authorization': 'Bearer $deviceToken'}),
    );

    return StaffClockInResult.fromJson(response.data ?? <String, Object?>{});
  }
}
