import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:novotron_mobile/src/app.dart';

void main() {
  testWidgets('boots to staff POS shell', (tester) async {
    FlutterSecureStorage.setMockInitialValues({});

    await tester.pumpWidget(const ProviderScope(child: NovotronApp()));
    await tester.pumpAndSettle();

    expect(find.text('Novotron AI'), findsOneWidget);
    expect(find.text('Staff POS'), findsWidgets);
    expect(find.text('dev API: http://localhost:8090'), findsOneWidget);
    expect(find.text('Unpaired'), findsOneWidget);
  });
}
