import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:novotron_mobile/src/app.dart';

void main() {
  testWidgets('boots to placeholder home', (tester) async {
    await tester.pumpWidget(const ProviderScope(child: NovotronApp()));
    await tester.pumpAndSettle();

    expect(find.text('Novotron AI'), findsOneWidget);
    expect(find.text('Offline POS'), findsOneWidget);
    expect(find.text('Flavor: dev'), findsOneWidget);
    expect(find.text('API: http://localhost:8090'), findsOneWidget);
  });
}
