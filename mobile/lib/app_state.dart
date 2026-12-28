import 'package:flutter/foundation.dart';

import 'api.dart';
import 'security.dart';

/// Holds the session and persists it through the encrypted native store.
class AppState extends ChangeNotifier {
  AppState() : api = Api(Security());

  final Api api;
  Security get security => api.security;
  bool loaded = false;
  String? lastDeviceId; // survives logout so the next login can use this device

  bool get signedIn => api.tokens != null;

  Future<void> load() async {
    api.baseUrl = await security.read('server_url') ?? api.baseUrl;
    final access = await security.read('access_token');
    final refresh = await security.read('refresh_token');
    lastDeviceId = await security.read('device_id');
    if (access != null && refresh != null && lastDeviceId != null) {
      api.tokens = Tokens(access, refresh, lastDeviceId!);
    }
    api.onTokens = _persist;
    loaded = true;
    notifyListeners();
  }

  Future<void> _persist(Tokens? t) async {
    if (t == null) {
      await security.delete('access_token');
      await security.delete('refresh_token');
    } else {
      lastDeviceId = t.deviceId;
      await security.write('access_token', t.access);
      await security.write('refresh_token', t.refresh);
      await security.write('device_id', t.deviceId);
    }
    notifyListeners();
  }

  Future<void> setServer(String url) async {
    api.baseUrl = url.trim().replaceAll(RegExp(r'/+$'), '');
    await security.write('server_url', api.baseUrl);
    notifyListeners();
  }

  /// Forgets this phone entirely (keys included): it will enroll as new.
  Future<void> resetDevice() async {
    await security.resetDevice();
    api.tokens = null;
    lastDeviceId = null;
    await security.write('server_url', api.baseUrl);
    notifyListeners();
  }
}
