// End-to-end test of the app's API client against a running server.
//
// Skipped unless E2E_SERVER is set, e.g.:
//   E2E_SERVER=http://127.0.0.1:8080 JAVA=/path/to/java flutter test test/api_e2e_test.dart
//
// The server must run with SMS_PROVIDER=simulated (codes are read from /dev/sms,
// liveness is passed at /dev/liveness). Signing uses a Java helper with the same
// JCA calls as the Android Keystore module.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:payments_app/api.dart';
import 'package:payments_app/security.dart';

class JavaKeys {
  JavaKeys._(this._proc, this._lines);
  final Process _proc;
  final Stream<String> _lines;
  late final StreamIterator<String> _it = StreamIterator(_lines);

  static Future<JavaKeys> start(String java) async {
    final p = await Process.start(java, ['test/support/KeyHelper.java']);
    p.stderr.transform(utf8.decoder).listen(stderr.write);
    return JavaKeys._(p, p.stdout.transform(utf8.decoder).transform(const LineSplitter()));
  }

  Future<String> cmd(String line) async {
    _proc.stdin.writeln(line);
    await _proc.stdin.flush();
    await _it.moveNext();
    return _it.current;
  }

  void close() => _proc.kill();
}

/// Security backed by the Java helper instead of the Android Keystore.
class FakeSecurity extends Security {
  FakeSecurity(this.keys, this.file, {this.fingerprint = false});
  bool fingerprint;
  final JavaKeys keys;
  final String file;
  String? _pub;

  @override
  Future<String> deviceKey() async => _pub ??= await keys.cmd('gen $file');
  @override
  Future<String?> approvalKey() async => fingerprint ? keys.cmd('gen $file.approval') : null;
  @override
  Future<String> signApproval(String message, {required String title, required String subtitle}) =>
      keys.cmd('sign $file.approval ${base64.encode(utf8.encode(message))}');
  @override
  Future<String> sign(String message) async {
    await deviceKey();
    return keys.cmd('sign $file ${base64.encode(utf8.encode(message))}');
  }

  @override
  Future<String> sha256Hex(List<int> data) => keys.cmd(data.isEmpty ? 'sha' : 'sha ${base64.encode(data)}');
  @override
  Future<String> deviceModel() async => 'Test Phone';
}

Future<String> fetch(String url, {String method = 'GET'}) async {
  final c = HttpClient();
  final req = await c.openUrl(method, Uri.parse(url));
  final res = await req.close();
  final body = await res.transform(utf8.decoder).join();
  c.close();
  return body;
}

Future<String> codeFor(String server, String phone) async {
  final html = await fetch('$server/dev/sms?phone=$phone');
  return RegExp(r'code is (\d{6})').firstMatch(html)!.group(1)!;
}

void main() {
  final server = Platform.environment['E2E_SERVER'];
  final java = Platform.environment['JAVA'] ?? 'java';
  late JavaKeys keys;
  late Directory tmp;

  setUpAll(() async {
    if (server == null) return;
    keys = await JavaKeys.start(java);
    tmp = await Directory.systemTemp.createTemp('e2e_keys');
  });
  tearDownAll(() {
    if (server == null) return;
    keys.close();
    tmp.deleteSync(recursive: true);
  });

  Future<Api> newPhone(String name, {bool fingerprint = false}) async {
    final api = Api(FakeSecurity(keys, '${tmp.path}/$name.key', fingerprint: fingerprint));
    api.baseUrl = server!;
    return api;
  }

  Future<Api> signup(String phone, String handle, {bool fingerprint = false}) async {
    final api = await newPhone(handle, fingerprint: fingerprint);
    final otpId = await api.signupStart(phone);
    final token = await api.signupVerify(otpId, await codeFor(server!, phone));
    await api.signupComplete(token, handle, 's3cret-pass');
    return api;
  }

  test(
    'signup, verify, top up, transfer, refresh, new device, logout',
    () async {
      final stamp = DateTime.now().millisecondsSinceEpoch % 10000000;
      final phoneA = '080${stamp.toString().padLeft(8, '0')}';
      final phoneB = '081${stamp.toString().padLeft(8, '0')}';
      final a = await signup(phoneA, 'ada$stamp');
      final b = await signup(phoneB, 'bola$stamp', fingerprint: true);

      var me = await a.get('/v1/me');
      expect(me['balance_kobo'], 0);
      expect(me['user']['kyc_tier'], 0);

      // Tier 0 cannot add money; verifying a BVN unlocks it.
      await expectLater(
        a.signed(
          'POST',
          '/v1/topups',
          body: {'amount': 100000, 'channel': 'card'},
          idempotencyKey: Api.newIdempotencyKey(),
        ),
        throwsA(isA<ApiException>().having((e) => e.code, 'code', 'kyc_required')),
      );
      await a.signed('POST', '/v1/kyc', body: {'bvn': '22212345678'}, idempotencyKey: Api.newIdempotencyKey());
      final topup = await a.signed(
        'POST',
        '/v1/topups',
        body: {'amount': 2000000, 'channel': 'card'},
        idempotencyKey: Api.newIdempotencyKey(),
      );
      expect(topup['state'], 'SUCCEEDED');

      // No approval, no transfer.
      final key = Api.newIdempotencyKey();
      Matcher code(String c) => throwsA(isA<ApiException>().having((e) => e.code, 'code', c));
      await expectLater(a.transfer('bola$stamp', 750000, key, {}), code('approval_required'));

      // Ada's phone has no fingerprint: she approves with her PIN. A wrong PIN is
      // refused, and a retry after success moves no more money.
      await expectLater(a.setPin('123456'), code('weak_pin'));
      await a.setPin('194726');
      final approval = await a.approveTransfer('bola$stamp', 750000, key);
      expect(approval.methods, ['PIN']);
      Future<Map<String, String>> withPin(String pin) async => {
        'X-Approval-Id': approval.id,
        'X-Approval-Signature': await a.security.sign(approval.message),
        'X-Approval-Pin': pin,
      };
      await expectLater(a.transfer('bola$stamp', 750000, key, await withPin('111222')), code('wrong_pin'));
      await a.transfer('bola$stamp', 750000, key, await withPin('194726'));
      await a.transfer('bola$stamp', 750000, key, await withPin('194726'));
      expect((await a.get('/v1/me'))['balance_kobo'], 1250000);
      expect((await b.get('/v1/me'))['balance_kobo'], 750000);
      final st = await b.get('/v1/statements');
      expect((st['lines'] as List).length, 1);

      // Bola's phone has one: the approval key signs, and the PIN is not offered.
      await b.signed('POST', '/v1/kyc', body: {'bvn': '22212345679'}, idempotencyKey: Api.newIdempotencyKey());
      final back = Api.newIdempotencyKey();
      final bio = await b.approveTransfer('ada$stamp', 50000, back);
      expect(bio.methods, ['BIOMETRIC']);
      await b.transfer('ada$stamp', 50000, back, {
        'X-Approval-Id': bio.id,
        'X-Approval-Signature': await b.security.signApproval(bio.message, title: '', subtitle: ''),
      });
      expect((await a.get('/v1/me'))['balance_kobo'], 1300000);

      // Change the PIN with the old one.
      final change = Api.newIdempotencyKey();
      final pc = await a.approvePinChange(change);
      await a.changePin('830275', change, {
        'X-Approval-Id': pc.id,
        'X-Approval-Signature': await a.security.sign(pc.message),
        'X-Approval-Pin': '194726',
      });

      // Five wrong tries lock the PIN; the password, a code and the selfie check
      // reset it. Signup and this reset stay within the limit of 3 codes.
      final lock = Api.newIdempotencyKey();
      final lc = await a.approvePinChange(lock);
      Future<void> guess(String pin) async => a.changePin('550183', lock, {
        'X-Approval-Id': lc.id,
        'X-Approval-Signature': await a.security.sign(lc.message),
        'X-Approval-Pin': pin,
      });
      for (var i = 0; i < 4; i++) {
        await expectLater(guess('111222'), code('wrong_pin'));
      }
      await expectLater(guess('111222'), code('pin_locked'));
      await expectLater(a.startPinReset('not-my-password'), code('wrong_password'));
      final reset = (await a.startPinReset('s3cret-pass'))['reset_id'] as String;
      await a.pinResetCode(reset, await codeFor(server!, phoneA));
      await expectLater(a.completePinReset(reset, '662918'), code('pin_reset_incomplete'));
      await fetch('$server/dev/liveness/$reset/pass', method: 'POST');
      expect((await a.pinResetStatus(reset))['steps'], isEmpty);
      await a.completePinReset(reset, '662918');
      expect((await a.get('/v1/me'))['approval']['pin_locked'], isFalse);

      // Refresh rotates; a lapsed access token is refreshed transparently.
      final before = a.tokens!.refresh;
      await a.refresh();
      expect(a.tokens!.refresh, isNot(before));
      a.tokens = Tokens('not-a-valid-token', a.tokens!.refresh, a.tokens!.deviceId);
      expect((await a.get('/v1/me'))['user']['handle'], 'ada$stamp');

      // Logging in again on the same phone uses its device.
      final relogin = await a.login(phoneA, 's3cret-pass', knownDeviceId: a.tokens!.deviceId);
      expect(relogin, isNull);

      // A new phone: code, liveness passed by hand, then the old phone is out.
      final a2 = await newPhone('ada2');
      final enrollmentId = await a2.login('ada$stamp', 's3cret-pass');
      expect(enrollmentId, isNotNull);
      final afterOtp = await a2.enrollmentOtp(enrollmentId!, await codeFor(server, phoneA));
      expect(afterOtp['steps'], ['liveness']);
      await fetch('$server/dev/liveness/$enrollmentId/pass', method: 'POST');
      expect((await a2.enrollmentStatus(enrollmentId))['steps'], isEmpty);
      await a2.enrollmentComplete(enrollmentId);
      expect((await a2.get('/v1/me'))['balance_kobo'], 1300000);
      await expectLater(a.get('/v1/me'), throwsA(isA<SessionExpired>()));

      // Logout ends the new phone's session.
      await a2.logout();
      expect(a2.tokens, isNull);
    },
    skip: server == null ? 'set E2E_SERVER to run' : null,
    timeout: const Timeout(Duration(minutes: 3)),
  );
}
