import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:payments_app/api.dart';
import 'package:payments_app/app_state.dart';
import 'package:payments_app/screens/money_screens.dart';
import 'package:payments_app/security.dart';
import 'package:payments_app/ui.dart';

class FakeSecurity extends Security {
  @override
  Future<String> sign(String message) async => 'device-signature';
  @override
  Future<String> signApproval(String message, {required String title, required String subtitle}) async =>
      throw ApprovalFailed('approval_cancelled');
}

/// Records transfers and answers them from a script.
class FakeApi extends Api {
  FakeApi(this.methods, this.script) : super(FakeSecurity()) {
    tokens = Tokens('a', 'r', 'dev_1');
  }
  final List<String> methods;
  final List<Object> script; // a response map, or an exception to throw
  final sent = <(String, String?)>[]; // (idempotency key, PIN)
  final keys = <String>[];

  @override
  Future<Approval> approveTransfer(String handle, int kobo, String idempotencyKey) async {
    keys.add(idempotencyKey);
    return challenge(handle: handle, kobo: kobo, idem: idempotencyKey, methods: methods);
  }

  @override
  Future<Map<String, dynamic>> transfer(
    String handle,
    int kobo,
    String idempotencyKey,
    Map<String, String> approval, {
    Duration retryDelay = Duration.zero,
  }) async {
    sent.add((idempotencyKey, approval['X-Approval-Pin']));
    final next = script.removeAt(0);
    if (next is Exception) throw next;
    return next as Map<String, dynamic>;
  }
}

class FakeState extends AppState {
  FakeState(this._api);
  final Api _api;
  @override
  Api get api => _api;
}

Approval challenge({
  String handle = 'bola',
  int kobo = 5000,
  String idem = 'k',
  List<String> methods = const ['PIN'],
  String? signedHandle,
  int? signedKobo,
}) {
  final amount = signedKobo ?? kobo, who = '@${signedHandle ?? handle}';
  return Approval.checked(
    {
      'challenge_id': 'apc_1',
      'methods': methods,
      'message': 'approve/v1\napc_1\nn\nTRANSFER\nusr_a\ndev_1\n$idem\n$amount\nNGN\n0\n$amount\nusr_b\n$who\n$who',
    },
    action: 'TRANSFER',
    deviceId: 'dev_1',
    idempotencyKey: idem,
    amount: kobo,
    display: '@$handle',
  );
}

const paid = {'state': 'SUCCEEDED', 'reference': 'pay_1'};

Future<void> open(WidgetTester t, FakeApi api) => t.pumpWidget(
  AppScope(
    state: FakeState(api),
    child: const MaterialApp(home: SendScreen()),
  ),
);

Future<void> fill(WidgetTester t, String handle, String amount) async {
  await t.enterText(find.byType(TextField).at(0), handle);
  await t.enterText(find.byType(TextField).at(1), amount);
}

Future<void> tapText(WidgetTester t, String text) async {
  await t.tap(find.text(text).last);
  // Not pumpAndSettle: the busy button's spinner never settles behind a dialog.
  for (var i = 0; i < 10; i++) {
    await t.pump(const Duration(milliseconds: 100));
  }
}

Future<void> enterPin(WidgetTester t, String pin) async {
  await t.enterText(find.byType(TextField).last, pin);
  await t.pump();
  await tapText(t, 'Approve');
}

void main() {
  test('a challenge that says something else is never signed', () {
    expect(challenge().id, 'apc_1');
    final mismatch = throwsA(isA<ApiException>().having((e) => e.code, 'code', 'approval_mismatch'));
    expect(() => challenge(signedKobo: 500000), mismatch);
    expect(() => challenge(signedHandle: 'eve'), mismatch);
  });

  testWidgets('a wrong PIN asks again, with the same key', (t) async {
    final api = FakeApi(
      ['PIN'],
      [
        ApiException(403, 'wrong_pin', {'attempts_left': 4}),
        paid,
      ],
    );
    await open(t, api);
    await fill(t, 'bola', '50');
    await tapText(t, 'Continue');
    expect(find.textContaining('Send ₦50.00 to @bola?'), findsOneWidget);
    await tapText(t, 'Approve');
    await enterPin(t, '111222');
    expect(find.text('Wrong PIN. 4 tries left.'), findsOneWidget);
    await enterPin(t, '194726');
    expect(find.text('Sent ₦50.00 to @bola'), findsOneWidget);
    expect(api.sent.map((s) => s.$2), ['111222', '194726']);
    expect(api.sent.map((s) => s.$1).toSet(), hasLength(1));
  });

  testWidgets('an unknown outcome locks the form and re-asks with the same key', (t) async {
    final api = FakeApi(['PIN'], [ApiException(0, 'network_unreachable'), paid]);
    await open(t, api);
    await fill(t, 'bola', '50');
    await tapText(t, 'Continue');
    await tapText(t, 'Approve');
    await enterPin(t, '194726');
    expect(find.text("We don't know yet if this went through"), findsOneWidget);
    expect(t.widget<TextField>(find.byType(TextField).first).enabled, isFalse);
    await tapText(t, 'Check again');
    expect(find.text('Sent ₦50.00 to @bola'), findsOneWidget);
    expect(api.sent, hasLength(2));
    expect(api.sent[0], api.sent[1]);
    expect(api.keys, hasLength(1), reason: 'no second approval');
  });

  testWidgets('cancelling the fingerprint sends nothing; new details get a new key', (t) async {
    final api = FakeApi(['BIOMETRIC'], []);
    await open(t, api);
    for (final amount in ['50', '50', '60']) {
      await fill(t, 'bola', amount);
      await tapText(t, 'Continue');
      await tapText(t, 'Approve');
    }
    expect(api.sent, isEmpty);
    expect(api.keys[0], api.keys[1]);
    expect(api.keys[2], isNot(api.keys[0]));
  });
}
