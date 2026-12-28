import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../ui.dart';
import 'approve.dart';
import 'code_entry.dart';
import 'login.dart';

enum _Step { password, code, liveness, pin }

/// Replaces a locked or forgotten PIN (ADR 0016 §5): the password, an SMS code
/// and a selfie check, then the new PIN. Pops true when the PIN was changed.
class ResetPinScreen extends StatefulWidget {
  const ResetPinScreen({super.key});

  @override
  State<ResetPinScreen> createState() => _ResetPinScreenState();
}

class _ResetPinScreenState extends State<ResetPinScreen> {
  final _password = TextEditingController();
  final _pin = TextEditingController();
  final _again = TextEditingController();
  _Step _step = _Step.password;
  String _id = '';

  @override
  void dispose() {
    _password.dispose();
    _pin.dispose();
    _again.dispose();
    super.dispose();
  }

  Api get _api => AppScope.of(context).api;

  /// Also sends a new code: the server cancels the earlier reset.
  Future<void> _start() async {
    final reset = await _api.startPinReset(_password.text);
    _id = reset['reset_id'] as String;
    if (mounted) setState(() => _step = _Step.code);
  }

  Future<void> _submitCode(String code) async {
    await _api.pinResetCode(_id, code);
    if (mounted) setState(() => _step = _Step.liveness);
  }

  Future<void> _save() async {
    if (_pin.text != _again.text) throw ApiException(422, 'pin_mismatch');
    await _api.completePinReset(_id, _pin.text);
    if (mounted) Navigator.pop(context, true);
  }

  @override
  Widget build(BuildContext context) => switch (_step) {
    _Step.password => FormPage(
      title: 'Reset your PIN',
      subtitle: "First, your password. Then we'll text you a code and check it's you with a selfie.",
      children: [
        TextField(
          controller: _password,
          autofocus: true,
          obscureText: true,
          decoration: const InputDecoration(labelText: 'Password'),
          onChanged: (_) => setState(() {}),
        ),
        const SizedBox(height: 24),
        BusyButton(label: 'Continue', onPressed: _password.text.isEmpty ? null : _start),
      ],
    ),
    _Step.code => CodeEntryScreen(
      phoneHint: 'the phone number on your account',
      onSubmit: _submitCode,
      onResend: _start,
    ),
    _Step.liveness => LivenessWaitScreen(
      status: () => _api.pinResetStatus(_id),
      onPassed: () async {
        if (mounted) setState(() => _step = _Step.pin);
      },
      waiting: 'Resetting your PIN needs a selfie check.',
      failed:
          "Your PIN wasn't changed. If the selfie check failed 3 times, security changes are blocked for "
          "24 hours. Contact support if this wasn't you.",
    ),
    _Step.pin => FormPage(
      title: 'Choose a new PIN',
      subtitle: 'Avoid runs like 123456 and the end of your phone number. We never ask for it by phone or text.',
      children: [
        PinField(controller: _pin, label: 'New PIN', onChanged: () => setState(() {})),
        const SizedBox(height: 16),
        PinField(controller: _again, label: 'Enter it again', onChanged: () => setState(() {})),
        const SizedBox(height: 24),
        BusyButton(label: 'Save PIN', onPressed: _pin.text.length == 6 && _again.text.length == 6 ? _save : null),
      ],
    ),
  };
}
