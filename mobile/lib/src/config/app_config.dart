import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

enum AppFlavor {
  dev('dev'),
  prod('prod');

  const AppFlavor(this.label);

  final String label;

  static AppFlavor fromString(String value) {
    return switch (value.toLowerCase()) {
      'prod' || 'production' => AppFlavor.prod,
      _ => AppFlavor.dev,
    };
  }
}

class AppConfig {
  const AppConfig({
    required this.flavor,
    required this.apiBaseUrl,
  });

  factory AppConfig.fromEnvironment() {
    const flavorValue = String.fromEnvironment(
      'APP_FLAVOR',
      defaultValue: 'dev',
    );
    const apiBaseUrl = String.fromEnvironment('API_BASE_URL');
    final flavor = AppFlavor.fromString(flavorValue);

    return AppConfig(
      flavor: flavor,
      apiBaseUrl: apiBaseUrl.isNotEmpty
          ? apiBaseUrl
          : switch (flavor) {
              AppFlavor.dev => 'http://localhost:8090',
              AppFlavor.prod => 'https://api.novotron.ai',
            },
    );
  }

  final AppFlavor flavor;
  final String apiBaseUrl;

  bool get isProduction => flavor == AppFlavor.prod;
}

final appConfigProvider = Provider<AppConfig>((ref) {
  return AppConfig.fromEnvironment();
});

final dioProvider = Provider<Dio>((ref) {
  final config = ref.watch(appConfigProvider);
  return Dio(
    BaseOptions(
      baseUrl: config.apiBaseUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(seconds: 20),
      sendTimeout: const Duration(seconds: 20),
      headers: {'accept': 'application/json'},
    ),
  );
});
