import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../ui.dart';
import 'code_entry.dart';

class LoginScreen extends StatefulWidget {
  const LoginScreen({super.key});

  @override
  State<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends State<LoginScreen> {
  final _id = TextEditingController();
  final _password = TextEditingController();

  @override
  Widget build(BuildContext context) {
    final state = AppScope.of(context);
    return FormPage(
      title: 'Welcome back',
      children: [
        TextField(
          controller: _id,
          autocorrect: false,
          decoration: const InputDecoration(labelText: 'Phone number or username'),
        ),
        const SizedBox(height: 16),
        TextField(
          controller: _password,
          obscureText: true,
          decoration: const InputDecoration(labelText: 'Password'),
        ),
        const SizedBox(height: 24),
        BusyButton(
          label: 'Log in',
          onPressed: () async {
            final enrollmentId = await state.api.login(_id.text, _password.text, knownDeviceId: state.lastDeviceId);
            if (!context.mounted) return;
            if (enrollmentId == null) {
              backToRoot(context);
              return;
            }
            // A new phone for this account: SMS code, then a liveness check.
            await Navigator.push(
              context,
              MaterialPageRoute(
                builder: (_) => CodeEntryScreen(
                  phoneHint: 'the phone number on your account',
                  onSubmit: (code) async {
                    final e = await state.api.enrollmentOtp(enrollmentId, code);
                    if (!context.mounted) return;
                    if ((e['steps'] as List).isEmpty) {
                      await state.api.enrollmentComplete(enrollmentId);
                      if (context.mounted) backToRoot(context);
                      return;
                    }
                    await Navigator.push(
                      context,
                      MaterialPageRoute(
                        builder: (_) => LivenessWaitScreen(
                          status: () => state.api.enrollmentStatus(enrollmentId),
                          onPassed: () async {
                            await state.api.enrollmentComplete(enrollmentId);
                            if (context.mounted) backToRoot(context);
                          },
                          waiting:
                              'A new phone needs a selfie check before it can use your account. '
                              'Your old phone will be signed out, and for 24 hours this phone has lower limits.',
                          failed:
                              'For your safety, new phones are blocked on this account for 24 hours. '
                              "Contact support if this wasn't you.",
                        ),
                      ),
                    );
                  },
                ),
              ),
            );
          },
        ),
      ],
    );
  }
}

/// Waits for a selfie check on a new device or a PIN reset. In the prototype an
/// operator passes or fails it at /dev/liveness; the screen polls [status] until
/// it is decided, then calls [onPassed].
class LivenessWaitScreen extends StatefulWidget {
  const LivenessWaitScreen({
    super.key,
    required this.status,
    required this.onPassed,
    required this.waiting,
    required this.failed,
  });
  final Future<Map<String, dynamic>> Function() status;
  final Future<void> Function() onPassed;
  final String waiting;
  final String failed;

  @override
  State<LivenessWaitScreen> createState() => _LivenessWaitScreenState();
}

class _LivenessWaitScreenState extends State<LivenessWaitScreen> {
  Timer? _timer;
  String _status = 'OPEN';
  int _failures = 0;
  bool _completing = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _timer ??= Timer.periodic(const Duration(seconds: 3), (_) => _poll());
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _poll() async {
    try {
      final e = await widget.status();
      if (!mounted) return;
      setState(() {
        _status = e['status'] as String;
        _failures = e['liveness_failures'] as int;
      });
      if (_status == 'OPEN' && (e['steps'] as List).isEmpty && !_completing) {
        _completing = true;
        _timer?.cancel();
        await widget.onPassed();
      } else if (_status != 'OPEN') {
        _timer?.cancel();
      }
    } catch (e) {
      if (mounted) showError(context, e);
    }
  }

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    final scheme = Theme.of(context).colorScheme;
    final failed = _status == 'CANCELLED' || _status == 'EXPIRED';
    return FormPage(
      title: failed ? "We couldn't confirm it's you" : 'Confirming it\'s you',
      subtitle: failed ? widget.failed : widget.waiting,
      children: [
        if (!failed) ...[
          const Center(child: CircularProgressIndicator()),
          const SizedBox(height: 24),
          if (_failures > 0)
            Text(
              'That check didn\'t match ($_failures of 3). Hold the phone at eye level in good light.',
              style: TextStyle(color: scheme.error),
            ),
          const SizedBox(height: 16),
          Card(
            child: Padding(
              padding: const EdgeInsets.all(12),
              child: Text(
                'Prototype: there is no camera check. Pass or fail it by hand at '
                '${api.baseUrl}/dev/liveness.',
              ),
            ),
          ),
        ] else
          FilledButton(onPressed: () => backToRoot(context), child: const Text('Back to start')),
      ],
    );
  }
}
