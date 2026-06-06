import 'package:dio/dio.dart';

class OwnerDigest {
  const OwnerDigest({
    required this.outletName,
    required this.businessDate,
    required this.netSales,
    required this.billsCount,
    required this.paymentMix,
    required this.discountValue,
    required this.cancellationValue,
    required this.postPaymentEdits,
    required this.totalValueAtRisk,
    required this.alerts,
  });

  factory OwnerDigest.empty() {
    return const OwnerDigest(
      outletName: 'All outlets',
      businessDate: '',
      netSales: 0,
      billsCount: 0,
      paymentMix: {},
      discountValue: 0,
      cancellationValue: 0,
      postPaymentEdits: 0,
      totalValueAtRisk: 0,
      alerts: [],
    );
  }

  factory OwnerDigest.fromJson(Map<String, Object?> json) {
    final paymentMix = (json['payment_mix'] as Map<String, Object?>? ?? {}).map(
      (key, value) => MapEntry(key, _asInt(value)),
    );
    final alerts = (json['alerts'] as List<Object?>? ?? const [])
        .cast<Map<String, Object?>>()
        .map(DigestAlert.fromJson)
        .toList(growable: false);

    return OwnerDigest(
      outletName: json['outlet_name'] as String? ?? 'All outlets',
      businessDate: json['business_date'] as String? ?? '',
      netSales: _asInt(json['net_sales']),
      billsCount: _asInt(json['bills_count']),
      paymentMix: paymentMix,
      discountValue: _asInt(json['discount_value']),
      cancellationValue: _asInt(json['cancellation_value']),
      postPaymentEdits: _asInt(json['post_payment_edits']),
      totalValueAtRisk: _asInt(json['total_value_at_risk']),
      alerts: alerts,
    );
  }

  final String outletName;
  final String businessDate;
  final int netSales;
  final int billsCount;
  final Map<String, int> paymentMix;
  final int discountValue;
  final int cancellationValue;
  final int postPaymentEdits;
  final int totalValueAtRisk;
  final List<DigestAlert> alerts;
}

class DigestAlert {
  const DigestAlert({
    required this.alertId,
    required this.title,
    required this.severity,
    required this.valueAtRisk,
    required this.shortReason,
    required this.deepLink,
  });

  factory DigestAlert.fromJson(Map<String, Object?> json) {
    return DigestAlert(
      alertId: json['alert_id'] as String? ?? '',
      title: json['title'] as String? ?? 'Alert',
      severity: json['severity'] as String? ?? 'medium',
      valueAtRisk: _asInt(json['value_at_risk']),
      shortReason: json['short_reason'] as String? ?? '',
      deepLink: json['deep_link'] as String? ?? '',
    );
  }

  final String alertId;
  final String title;
  final String severity;
  final int valueAtRisk;
  final String shortReason;
  final String deepLink;
}

class OwnerAlertFeed {
  const OwnerAlertFeed({required this.alerts, required this.limit});

  factory OwnerAlertFeed.fromJson(Map<String, Object?> json) {
    final alerts = (json['alerts'] as List<Object?>? ?? const [])
        .cast<Map<String, Object?>>()
        .map(OwnerAlertSummary.fromJson)
        .toList(growable: false);

    return OwnerAlertFeed(alerts: alerts, limit: _asInt(json['limit']));
  }

  final List<OwnerAlertSummary> alerts;
  final int limit;
}

class OwnerAlertSummary {
  const OwnerAlertSummary({
    required this.id,
    required this.outletId,
    required this.ruleKey,
    required this.severity,
    required this.summaryText,
    required this.status,
    required this.visibility,
    required this.createdAt,
    required this.numbers,
    this.staffId,
    this.shiftSessionId,
    this.reviewNote,
  });

  factory OwnerAlertSummary.fromJson(Map<String, Object?> json) {
    return OwnerAlertSummary(
      id: json['id'] as String? ?? '',
      outletId: json['outlet_id'] as String? ?? '',
      ruleKey: json['rule_key'] as String? ?? '',
      severity: json['severity'] as String? ?? '',
      staffId: json['staff_id'] as String?,
      shiftSessionId: json['shift_session_id'] as String?,
      summaryText: json['summary_text'] as String? ?? '',
      status: json['status'] as String? ?? '',
      visibility: json['visibility'] as String? ?? '',
      createdAt:
          DateTime.tryParse(json['created_at'] as String? ?? '') ??
          DateTime.fromMillisecondsSinceEpoch(0, isUtc: true),
      numbers: AlertNumbers.fromJson(
        json['numbers'] as Map<String, Object?>? ?? const {},
      ),
      reviewNote: json['review_note'] as String?,
    );
  }

  final String id;
  final String outletId;
  final String ruleKey;
  final String severity;
  final String? staffId;
  final String? shiftSessionId;
  final String summaryText;
  final String status;
  final String visibility;
  final DateTime createdAt;
  final AlertNumbers numbers;
  final String? reviewNote;
}

class AlertNumbers {
  const AlertNumbers({required this.counts, required this.baseline});

  factory AlertNumbers.fromJson(Map<String, Object?> json) {
    return AlertNumbers(
      counts: _numMap(json['counts'] as Map<String, Object?>? ?? const {}),
      baseline: _numMap(json['baseline'] as Map<String, Object?>? ?? const {}),
    );
  }

  final Map<String, double> counts;
  final Map<String, double> baseline;
}

class OwnerAlertDetail {
  const OwnerAlertDetail({required this.summary, required this.evidenceEvents});

  factory OwnerAlertDetail.fromJson(Map<String, Object?> json) {
    return OwnerAlertDetail(
      summary: OwnerAlertSummary.fromJson(json),
      evidenceEvents: (json['evidence_events'] as List<Object?>? ?? const [])
          .cast<Map<String, Object?>>()
          .map(AlertEvidenceEvent.fromJson)
          .toList(growable: false),
    );
  }

  final OwnerAlertSummary summary;
  final List<AlertEvidenceEvent> evidenceEvents;
}

class AlertEvidenceEvent {
  const AlertEvidenceEvent({
    required this.eventId,
    required this.type,
    required this.localSeq,
    required this.serverSeq,
    this.billId,
  });

  factory AlertEvidenceEvent.fromJson(Map<String, Object?> json) {
    return AlertEvidenceEvent(
      eventId: json['event_id'] as String? ?? '',
      type: json['type'] as String? ?? '',
      localSeq: _asInt(json['local_seq']),
      serverSeq: _asInt(json['server_seq']),
      billId: json['bill_id'] as String?,
    );
  }

  final String eventId;
  final String type;
  final int localSeq;
  final int serverSeq;
  final String? billId;
}

class AlertReviewResult {
  const AlertReviewResult({required this.alert, this.taskId});

  factory AlertReviewResult.fromJson(Map<String, Object?> json) {
    final task = json['task'] as Map<String, Object?>?;
    return AlertReviewResult(
      alert: OwnerAlertSummary.fromJson(
        json['alert'] as Map<String, Object?>? ?? const {},
      ),
      taskId: task?['id'] as String?,
    );
  }

  final OwnerAlertSummary alert;
  final String? taskId;
}

class OwnerApiClient {
  OwnerApiClient(this._dio, {this.tokenProvider});

  final Dio _dio;
  final Future<String?> Function()? tokenProvider;

  Future<OwnerDigest> getDigest({
    required String date,
    String? outletId,
  }) async {
    final response = await _dio.get<Map<String, Object?>>(
      '/v1/digest',
      queryParameters: {
        'date': date,
        if (outletId != null && outletId.isNotEmpty) 'outlet_id': outletId,
      },
      options: await _authOptions(),
    );

    return OwnerDigest.fromJson(response.data ?? <String, Object?>{});
  }

  Future<OwnerAlertFeed> listAlerts({
    required String date,
    String? outletId,
  }) async {
    final response = await _dio.get<Map<String, Object?>>(
      '/v1/alerts',
      queryParameters: {
        'date': date,
        'limit': 50,
        if (outletId != null && outletId.isNotEmpty) 'outlet_id': outletId,
      },
      options: await _authOptions(),
    );

    return OwnerAlertFeed.fromJson(response.data ?? <String, Object?>{});
  }

  Future<OwnerAlertDetail> getAlert(String alertId) async {
    final response = await _dio.get<Map<String, Object?>>(
      '/v1/alerts/$alertId',
      options: await _authOptions(),
    );

    return OwnerAlertDetail.fromJson(response.data ?? <String, Object?>{});
  }

  Future<AlertReviewResult> reviewAlert({
    required String alertId,
    required String decision,
    String? note,
    String? assigneeStaffId,
  }) async {
    final normalizedDecision = decision.trim().toLowerCase();
    final response = await _dio.post<Map<String, Object?>>(
      '/v1/alerts/$alertId/review',
      data: {
        'decision': normalizedDecision,
        if (note != null && note.trim().isNotEmpty) 'note': note.trim(),
        if (normalizedDecision == 'needs_followup' &&
            assigneeStaffId != null &&
            assigneeStaffId.trim().isNotEmpty)
          'task': {
            'assignee_staff_id': assigneeStaffId.trim(),
            'title': 'Follow up alert',
            'detail': note?.trim().isNotEmpty == true
                ? note!.trim()
                : 'Review alert evidence.',
          },
      },
      options: await _authOptions(),
    );

    return AlertReviewResult.fromJson(response.data ?? <String, Object?>{});
  }

  Future<Options?> _authOptions() async {
    final token = await tokenProvider?.call();
    if (token == null || token.trim().isEmpty) {
      return null;
    }

    return Options(headers: {'Authorization': 'Bearer $token'});
  }
}

int _asInt(Object? value) {
  if (value is int) {
    return value;
  }
  if (value is num) {
    return value.round();
  }
  return int.tryParse(value?.toString() ?? '') ?? 0;
}

Map<String, double> _numMap(Map<String, Object?> json) {
  return json.map((key, value) {
    if (value is num) {
      return MapEntry(key, value.toDouble());
    }
    return MapEntry(key, double.tryParse(value?.toString() ?? '') ?? 0);
  });
}
