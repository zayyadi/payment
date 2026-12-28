import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:payments_app/api.dart';
import 'package:payments_app/app_state.dart';
import 'package:payments_app/screens/pin_reset.dart';
import 'package:payments_app/security.dart';
import 'package:payments_app/ui.dart';

/// Answers signed requests and status polls from memory.
class FakeApi extends Api {
  FakeApi() : super(Security()) {
    tokens = Tokens('a', 'r', 'dev_1');
  }
  final sent = <String>[];
  var steps = <String>['otp', 'liveness'];
  var status = 'OPEN';
  var started = 0;
  ApiException? completeError;

  Map<String, dynamic> get _reset => {
    'reset_id': 'pnr_$started',
    'status': status,
    'steps': steps,
    'liveness_failures': 0,
  };

  @override
  Future<Map<String, dynamic>> signed(
    String method,
    String path, {
    Object? body,
    String? idempotencyKey,
    Map<String, String> headers = const {},
  }) async {
    sent.add('$path $body');
    if (path.endsWith('/reset')) started++;
    if (path.endsWith('/otp')) steps = ['liveness'];
    if (path.endsWith('/complete') && completeError != null) throw completeError!;
    return _reset;
  }

  @override
  Future<Map<String, dynamic>> get(String pathAndQuery) async => _reset;
}

class FakeState extends AppState {
  FakeState(this._api);
  final Api _api;
  @override
  Api get api => _api;
}

Future<void> settle(WidgetTester t) async {
  for (var i = 0; i < 10; i++) {
    await t.pump(const Duration(milliseconds: 100));
  }
}

Future<void> tapText(WidgetTester t, String text) async {
  await t.tap(find.text(text).last);
  await settle(t);
}

void main() {
  testWidgets('password, code (sent twice), selfie, then the new PIN', (t) async {
    final api = FakeApi();
    bool? result;
    await t.pumpWidget(
      AppScope(
        state: FakeState(api),
        child: MaterialApp(
          home: Builder(
            builder: (context) => TextButton(
              onPressed: () async => result = await Navigator.push<bool>(
                context,
                MaterialPageRoute(builder: (_) => const ResetPinScreen()),
              ),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tapText(t, 'open');
    await t.enterText(find.byType(TextField), 's3cret-pass');
    await t.pump();
    await tapText(t, 'Continue');
    await tapText(t, 'Send a new code');
    await t.enterText(find.byType(TextField), '482913');
    await t.pump();
    await tapText(t, 'Continue');
    expect(find.text("Confirming it's you"), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    expect(find.text('Choose a new PIN'), findsNothing, reason: 'the selfie is not decided yet');
    api.steps = [];
    await t.pump(const Duration(seconds: 3));
    await settle(t);
    expect(find.text('Choose a new PIN'), findsOneWidget);

    Future<void> choose(String pin, String again) async {
      await t.enterText(find.byType(TextField).at(0), pin);
      await t.enterText(find.byType(TextField).at(1), again);
      await t.pump();
      await tapText(t, 'Save PIN');
    }

    await choose('830275', '830276');
    expect(api.sent.where((s) => s.contains('complete')), isEmpty, reason: "the PINs don't match");
    await choose('830275', '830275');
    expect(result, isTrue);
    expect(api.sent, [
      '/v1/me/pin/reset {password: s3cret-pass}',
      '/v1/me/pin/reset {password: s3cret-pass}',
      '/v1/me/pin/reset/pnr_2/otp {code: 482913}',
      '/v1/me/pin/reset/pnr_2/complete {new_pin: 830275}',
    ]);
  });

  test('a lost answer to the last step is looked up, not assumed', () async {
    final api = FakeApi()..completeError = ApiException(0, 'network_unreachable');
    await expectLater(api.completePinReset('pnr_1', '830275'), throwsA(isA<ApiException>()));
    api.status = 'COMPLETED';
    await api.completePinReset('pnr_1', '830275');
    api.completeError = ApiException(422, 'weak_pin');
    await expectLater(api.completePinReset('pnr_1', '830275'), throwsA(isA<ApiException>()));
  });
}
