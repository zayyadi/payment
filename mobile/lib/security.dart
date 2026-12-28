import 'dart:convert';

import 'package:flutter/services.dart';

/// The biometric prompt did not produce a signature. [code] is
/// `approval_cancelled`, `approval_key_invalidated` (a fingerprint was added or
/// removed), `biometric_lockout` or `biometric_unavailable`.
class ApprovalFailed implements Exception {
  ApprovalFailed(this.code);
  final String code;
}

/// Bridge to the native security module (SecurityModule.kt). Private keys never
/// leave the Android Keystore; Dart only sees public keys and signatures.
class Security {
  static const _ch = MethodChannel('ng.payments/security');

  /// Base64 SPKI DER of the device key (created on first use).
  Future<String> deviceKey() async => (await _ch.invokeMethod<String>('ensureDeviceKey'))!;

  /// Base64 SPKI DER of the biometric-bound approval key, or null when the
  /// phone has no strong biometric enrolled.
  Future<String?> approvalKey() => _ch.invokeMethod<String>('ensureApprovalKey');

  /// Creates a replacement approval key (null when no biometric is enrolled).
  /// Call [promoteApprovalKey] once the server has accepted it.
  Future<String?> newApprovalKey() => _ch.invokeMethod<String>('newApprovalKey');
  Future<void> promoteApprovalKey() => _ch.invokeMethod('promoteApprovalKey');

  /// Signs [message] with the approval key after the system biometric prompt,
  /// which shows [title] and [subtitle]. Throws [ApprovalFailed].
  Future<String> signApproval(String message, {required String title, required String subtitle}) async {
    try {
      return (await _ch.invokeMethod<String>('signWithApprovalKey', {
        'message': Uint8List.fromList(utf8.encode(message)),
        'title': title,
        'subtitle': subtitle,
      }))!;
    } on PlatformException catch (e) {
      throw ApprovalFailed(e.code);
    }
  }

  Future<bool> isHardwareBacked() async => (await _ch.invokeMethod<bool>('isHardwareBacked')) ?? false;

  /// Base64 DER ECDSA signature over [message] with the device key.
  Future<String> sign(String message) async =>
      (await _ch.invokeMethod<String>('signWithDeviceKey', {'message': Uint8List.fromList(utf8.encode(message))}))!;

  Future<String> sha256Hex(List<int> data) async =>
      (await _ch.invokeMethod<String>('sha256Hex', {'data': Uint8List.fromList(data)}))!;

  Future<String> deviceModel() async => (await _ch.invokeMethod<String>('deviceModel')) ?? 'Android';

  Future<void> write(String name, String value) => _ch.invokeMethod('writeSecret', {'name': name, 'value': value});
  Future<String?> read(String name) => _ch.invokeMethod<String>('readSecret', {'name': name});
  Future<void> delete(String name) => _ch.invokeMethod('deleteSecret', {'name': name});

  /// Deletes the device's keys and stored tokens.
  Future<void> resetDevice() => _ch.invokeMethod('resetDevice');
}
