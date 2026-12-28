import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'security.dart';

/// An error answer from the server: [code] is the stable error code
/// (e.g. `insufficient_funds`), [status] the HTTP status.
class ApiException implements Exception {
  ApiException(this.status, this.code, [this.data]);
  final int status;
  final String code;
  final Map<String, dynamic>? data;

  /// The request may or may not have taken effect.
  bool get outcomeUnknown =>
      status == 0 && code == 'network_unreachable' || status >= 500 || code == 'payment_in_progress';

  @override
  String toString() => 'ApiException($status, $code)';
}

/// Thrown when the session cannot be recovered: the user must log in again.
class SessionExpired implements Exception {}

/// A challenge to approve one action (ADR 0016). [message] is the exact text the
/// phone signs; [methods] are the ways the server accepts.
class Approval {
  Approval._(this.id, this.message, this.methods);
  final String id;
  final String message;
  final List<String> methods;
  bool get biometric => methods.contains('BIOMETRIC');
  bool get pin => methods.contains('PIN');

  /// Parses a challenge and refuses it unless its message says exactly what this
  /// phone asked for, so the user never signs something other than what is on
  /// the screen.
  factory Approval.checked(
    Map<String, dynamic> j, {
    required String action,
    required String deviceId,
    required String idempotencyKey,
    int amount = 0,
    String display = '-',
    String? payee,
  }) {
    final message = j['message'] as String;
    final id = j['challenge_id'] as String;
    final f = message.split('\n');
    final ok =
        f.length == 14 &&
        f[0] == 'approve/v1' &&
        f[1] == id &&
        f[3] == action &&
        f[5] == deviceId &&
        f[6] == idempotencyKey &&
        f[7] == '$amount' &&
        f[8] == 'NGN' &&
        f[9] == '0' &&
        f[10] == '$amount' &&
        (payee == null || f[11] == payee) &&
        f[12] == display &&
        f[13] == display;
    if (!ok) throw ApiException(0, 'approval_mismatch');
    return Approval._(id, message, (j['methods'] as List).cast<String>());
  }
}

/// The tokens of a device session.
class Tokens {
  Tokens(this.access, this.refresh, this.deviceId);
  final String access;
  final String refresh;
  final String deviceId;

  factory Tokens.fromJson(Map<String, dynamic> j) =>
      Tokens(j['access_token'] as String, j['refresh_token'] as String, j['device_id'] as String);
}

/// HTTP client for the payments API (ADR 0015): device-signed state changes,
/// nonce-signed login and refresh, server-clock correction, and transparent
/// refresh when the 15-minute access token lapses.
class Api {
  Api(this.security);

  final Security security;
  final HttpClient _http = HttpClient()..connectionTimeout = const Duration(seconds: 10);
  String baseUrl = 'http://10.0.2.2:8080';
  Tokens? tokens;

  /// Called when tokens change (persist them) or are lost (null: logged out).
  void Function(Tokens?)? onTokens;

  /// Server time minus phone time, learnt from X-Server-Time.
  Duration _clockOffset = Duration.zero;
  Future<Tokens>? _refreshing;

  int get _serverNow => DateTime.now().add(_clockOffset).millisecondsSinceEpoch ~/ 1000;

  static String newIdempotencyKey() {
    final r = Random.secure();
    return List.generate(16, (_) => r.nextInt(256).toRadixString(16).padLeft(2, '0')).join();
  }

  // --- transport ----------------------------------------------------------------

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Object? body,
    Map<String, String> headers = const {},
  }) async {
    final uri = Uri.parse(baseUrl).resolve(path);
    final payload = body == null ? <int>[] : utf8.encode(jsonEncode(body));
    final HttpClientRequest req;
    try {
      req = await _http.openUrl(method, uri).timeout(const Duration(seconds: 15));
    } on Exception {
      throw ApiException(0, 'network_unreachable');
    }
    req.headers.contentType = ContentType.json;
    headers.forEach(req.headers.set);
    if (payload.isNotEmpty) req.add(payload);
    final HttpClientResponse res;
    final String text;
    try {
      res = await req.close().timeout(const Duration(seconds: 20));
      text = await res.transform(utf8.decoder).join();
    } on Exception {
      throw ApiException(0, 'network_unreachable');
    }
    final st = int.tryParse(res.headers.value('x-server-time') ?? '');
    if (st != null) {
      _clockOffset = Duration(seconds: st) - Duration(milliseconds: DateTime.now().millisecondsSinceEpoch);
    }
    final decoded = text.isEmpty ? <String, dynamic>{} : jsonDecode(text);
    final json = decoded is Map<String, dynamic> ? decoded : <String, dynamic>{'data': decoded};
    if (res.statusCode >= 400) {
      final data = json['data'];
      throw ApiException(
        res.statusCode,
        (json['error'] as String?) ?? 'http_${res.statusCode}',
        data is Map<String, dynamic> ? data : null,
      );
    }
    json['_status'] = res.statusCode;
    return json;
  }

  Future<String> nonce() async => (await _send('GET', '/v1/auth/nonce'))['nonce'] as String;

  // --- authenticated calls -----------------------------------------------------------

  /// GET with the bearer token, refreshing once if it has lapsed.
  Future<Map<String, dynamic>> get(String pathAndQuery) =>
      _authed(() => _send('GET', pathAndQuery, headers: {'Authorization': 'Bearer ${tokens!.access}'}));

  /// A state-changing request signed by the device key (ADR 0015 §4).
  Future<Map<String, dynamic>> signed(
    String method,
    String path, {
    Object? body,
    String? idempotencyKey,
    Map<String, String> headers = const {},
  }) => _authed(() => _signedOnce(method, path, body, idempotencyKey, headers, retrySkew: true));

  // --- approvals (ADR 0016) -------------------------------------------------------------

  Future<Approval> approveTransfer(String handle, int kobo, String idempotencyKey) async => Approval.checked(
    await signed(
      'POST',
      '/v1/approvals',
      body: {
        'action': 'TRANSFER',
        'idempotency_key': idempotencyKey,
        'details': {'recipient_handle': handle, 'amount': kobo},
      },
    ),
    action: 'TRANSFER',
    deviceId: tokens!.deviceId,
    idempotencyKey: idempotencyKey,
    amount: kobo,
    display: '@${handle.toLowerCase()}',
  );

  /// Sends money with an approval. A lost answer is retried with the same key and
  /// approval, which can never pay twice. If it still throws
  /// `network_unreachable` or `payment_in_progress`, the outcome is unknown:
  /// call again with the same arguments, never with a new key.
  Future<Map<String, dynamic>> transfer(
    String handle,
    int kobo,
    String idempotencyKey,
    Map<String, String> approval, {
    Duration retryDelay = const Duration(seconds: 2),
  }) async {
    for (var attempt = 1; ; attempt++) {
      try {
        return await signed(
          'POST',
          '/v1/transfers',
          body: {'recipient_handle': '@$handle', 'amount': kobo},
          idempotencyKey: idempotencyKey,
          headers: approval,
        );
      } on ApiException catch (e) {
        if (!e.outcomeUnknown || attempt == 3) rethrow;
        await Future<void>.delayed(retryDelay);
      }
    }
  }

  Future<void> setPin(String pin) => signed('POST', '/v1/me/pin', body: {'pin': pin});

  Future<Approval> approvePinChange(String idempotencyKey) async => Approval.checked(
    await signed('POST', '/v1/approvals', body: {'action': 'PIN_CHANGE', 'idempotency_key': idempotencyKey}),
    action: 'PIN_CHANGE',
    deviceId: tokens!.deviceId,
    idempotencyKey: idempotencyKey,
  );

  Future<void> changePin(String newPin, String idempotencyKey, Map<String, String> approval) =>
      signed('PUT', '/v1/me/pin', body: {'new_pin': newPin}, idempotencyKey: idempotencyKey, headers: approval);

  // --- PIN reset (ADR 0016 §5) ----------------------------------------------------------

  /// Checks the password, texts a code and returns the open reset.
  Future<Map<String, dynamic>> startPinReset(String password) =>
      signed('POST', '/v1/me/pin/reset', body: {'password': password});

  Future<Map<String, dynamic>> pinResetStatus(String id) => get('/v1/me/pin/reset/$id');

  Future<Map<String, dynamic>> pinResetCode(String id, String code) =>
      signed('POST', '/v1/me/pin/reset/$id/otp', body: {'code': code});

  /// Sets the new PIN. When the answer is lost, asks the server whether it took
  /// effect.
  Future<void> completePinReset(String id, String newPin) async {
    try {
      await signed('POST', '/v1/me/pin/reset/$id/complete', body: {'new_pin': newPin});
    } on ApiException catch (e) {
      if (!e.outcomeUnknown || (await pinResetStatus(id))['status'] != 'COMPLETED') rethrow;
    }
  }

  Future<Approval> approveNewKey(String publicKey, String idempotencyKey) async => Approval.checked(
    await signed(
      'POST',
      '/v1/approvals',
      body: {
        'action': 'APPROVAL_KEY',
        'idempotency_key': idempotencyKey,
        'details': {'public_key': publicKey},
      },
    ),
    action: 'APPROVAL_KEY',
    deviceId: tokens!.deviceId,
    idempotencyKey: idempotencyKey,
    payee: await security.sha256Hex(base64.decode(publicKey)),
  );

  Future<void> replaceApprovalKey(String publicKey, String idempotencyKey, Map<String, String> approval) => signed(
    'PUT',
    '/v1/devices/${tokens!.deviceId}/approval-key',
    body: {'public_key': publicKey},
    idempotencyKey: idempotencyKey,
    headers: approval,
  );

  Future<Map<String, dynamic>> _signedOnce(
    String method,
    String path,
    Object? body,
    String? idem,
    Map<String, String> extra, {
    required bool retrySkew,
  }) async {
    final t = tokens!;
    final payload = body == null ? <int>[] : utf8.encode(jsonEncode(body));
    final ts = _serverNow.toString();
    final bodyHash = await security.sha256Hex(payload);
    final sig = await security.sign('req/v1\n$method\n${Uri.parse(path).path}\n$ts\n${idem ?? '-'}\n$bodyHash');
    try {
      return await _send(
        method,
        path,
        body: body,
        headers: {
          'Authorization': 'Bearer ${t.access}',
          'X-Device-Id': t.deviceId,
          'X-Device-Ts': ts,
          'X-Device-Signature': sig,
          'Idempotency-Key': ?idem,
          ...extra,
        },
      );
    } on ApiException catch (e) {
      if (e.code == 'clock_skew' && retrySkew) {
        // _send already corrected the offset from X-Server-Time; try once more.
        return _signedOnce(method, path, body, idem, extra, retrySkew: false);
      }
      rethrow;
    }
  }

  Future<Map<String, dynamic>> _authed(Future<Map<String, dynamic>> Function() call) async {
    if (tokens == null) throw SessionExpired();
    try {
      return await call();
    } on ApiException catch (e) {
      if (e.status != 401 || e.code != 'unauthenticated') rethrow;
      await refresh();
      return call();
    }
  }

  /// Rotates the refresh token. Concurrent callers share one refresh.
  Future<Tokens> refresh() {
    return _refreshing ??= _doRefresh().whenComplete(() => _refreshing = null);
  }

  Future<Tokens> _doRefresh() async {
    final t = tokens;
    if (t == null) throw SessionExpired();
    try {
      final n = await nonce();
      final hash = await security.sha256Hex(utf8.encode(t.refresh));
      final sig = await security.sign('refresh/v1\n${t.deviceId}\n$n\n$hash');
      final j = await _send(
        'POST',
        '/v1/auth/refresh',
        body: {'refresh_token': t.refresh, 'device_id': t.deviceId, 'nonce': n, 'signature': sig},
      );
      _setTokens(Tokens.fromJson(j));
      return tokens!;
    } on ApiException catch (e) {
      if (e.status == 401) {
        _setTokens(null);
        throw SessionExpired();
      }
      rethrow;
    }
  }

  void _setTokens(Tokens? t) {
    tokens = t;
    onTokens?.call(t);
  }

  // --- signup, login, enrollment -------------------------------------------------------

  Future<String> signupStart(String phone) async =>
      (await _send('POST', '/v1/auth/signup/start', body: {'phone': phone}))['otp_id'] as String;

  Future<String> signupVerify(String otpId, String code) async =>
      (await _send('POST', '/v1/auth/signup/verify', body: {'otp_id': otpId, 'code': code}))['signup_token'] as String;

  Future<Map<String, dynamic>> _deviceBody() async => {
    'public_key': await security.deviceKey(),
    'approval_public_key': await security.approvalKey(),
    'platform': 'ANDROID',
    'model': await security.deviceModel(),
  };

  Future<void> signupComplete(String signupToken, String handle, String password) async {
    final j = await _send(
      'POST',
      '/v1/auth/signup/complete',
      body: {'signup_token': signupToken, 'handle': handle, 'password': password, 'device': await _deviceBody()},
    );
    _setTokens(Tokens.fromJson(j));
  }

  /// Logs in. Returns null when tokens were issued (this phone is the active
  /// device), or an enrollment id when this is a new device.
  Future<String?> login(String identifier, String password, {String? knownDeviceId}) async {
    if (knownDeviceId != null) {
      try {
        final n = await nonce();
        final j = await _send(
          'POST',
          '/v1/auth/login',
          body: {
            'identifier': identifier,
            'password': password,
            'device_id': knownDeviceId,
            'nonce': n,
            'signature': await security.sign('login/v1\n$knownDeviceId\n$n'),
          },
        );
        _setTokens(Tokens.fromJson(j));
        return null;
      } on ApiException catch (e) {
        if (e.code != 'device_not_active') rethrow; // fall through: enroll this phone again
      }
    }
    final n = await nonce();
    final j = await _send(
      'POST',
      '/v1/auth/login',
      body: {
        'identifier': identifier,
        'password': password,
        'device': await _deviceBody(),
        'nonce': n,
        'signature': await security.sign('login/v1\nnew\n$n'),
      },
    );
    return j['enrollment_id'] as String;
  }

  Future<Map<String, dynamic>> _enrollStep(String id, String step, {String? code}) async {
    final n = await nonce();
    return _send(
      'POST',
      '/v1/devices/enrollments/$id/$step',
      body: {'nonce': n, 'signature': await security.sign('enroll/v1\n$id\n$n'), 'code': ?code},
    );
  }

  Future<Map<String, dynamic>> enrollmentOtp(String id, String code) => _enrollStep(id, 'otp', code: code);

  Future<Map<String, dynamic>> enrollmentStatus(String id) => _send('GET', '/v1/devices/enrollments/$id');

  Future<void> enrollmentComplete(String id) async => _setTokens(Tokens.fromJson(await _enrollStep(id, 'complete')));

  Future<void> logout({bool everywhere = false}) async {
    try {
      await signed('POST', everywhere ? '/v1/auth/logout-all' : '/v1/auth/logout');
    } finally {
      _setTokens(null);
    }
  }
}
