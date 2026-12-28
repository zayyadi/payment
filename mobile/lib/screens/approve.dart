import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../security.dart';
import '../ui.dart';

/// Gets the user's approval for [approval] and calls [run] with the headers that
/// prove it: a fingerprint, or the PIN when the server offers it. A wrong PIN
/// asks again. Returns null when the user backs out.
Future<T?> withApproval<T>(
  BuildContext context,
  Approval approval, {
  required String title,
  required String subtitle,
  required Future<T> Function(Map<String, String> headers) run,
}) async {
  final security = AppScope.of(context).security;
  if (approval.biometric) {
    final String signature;
    try {
      signature = await security.signApproval(approval.message, title: title, subtitle: subtitle);
    } on ApprovalFailed catch (e) {
      if (e.code == 'approval_cancelled') return null;
      if (e.code != 'approval_key_invalidated') rethrow;
      if (!context.mounted) return null;
      await _offerFingerprintReset(context);
      return null;
    }
    return run({'X-Approval-Id': approval.id, 'X-Approval-Signature': signature});
  }
  if (!approval.pin) throw ApiException(0, 'no_approval_method');
  String? problem;
  while (true) {
    if (!context.mounted) return null;
    final pin = await _askPin(context, title: title, subtitle: subtitle, problem: problem);
    if (pin == null) return null;
    final signature = await security.sign(approval.message);
    try {
      return await run({'X-Approval-Id': approval.id, 'X-Approval-Signature': signature, 'X-Approval-Pin': pin});
    } on ApiException catch (e) {
      if (e.code != 'wrong_pin') rethrow;
      final left = e.data?['attempts_left'] as int? ?? 0;
      problem = 'Wrong PIN. $left ${left == 1 ? 'try' : 'tries'} left.';
    }
  }
}

/// After a fingerprint is added or removed, the old key is dead by design. A new
/// one needs the PIN (ADR 0016 §6).
Future<void> _offerFingerprintReset(BuildContext context) async {
  final go = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: const Text('Your fingerprints changed'),
      content: const Text(
        'For your safety, set up fingerprint approval again with your PIN. '
        'Lower limits apply for 24 hours.',
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('Not now')),
        FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('Set up again')),
      ],
    ),
  );
  if (go != true || !context.mounted) return;
  final api = AppScope.of(context).api;
  final key = await api.security.newApprovalKey();
  if (key == null) throw ApprovalFailed('biometric_unavailable');
  final idem = Api.newIdempotencyKey();
  final approval = await api.approveNewKey(key, idem);
  if (!context.mounted) return;
  final done = await withApproval(
    context,
    approval,
    title: 'Set up fingerprint approval',
    subtitle: 'Enter your PIN',
    run: (h) async {
      await api.replaceApprovalKey(key, idem, h);
      await api.security.promoteApprovalKey();
      return true;
    },
  );
  if (done == true && context.mounted) {
    ScaffoldMessenger.of(context)
        .showSnackBar(const SnackBar(content: Text('Fingerprint approval is ready. You can try again now.')));
  }
}

Future<String?> _askPin(BuildContext context, {required String title, required String subtitle, String? problem}) =>
    showDialog<String>(
      context: context,
      builder: (_) => _PinDialog(title: title, subtitle: subtitle, problem: problem),
    );

class _PinDialog extends StatefulWidget {
  const _PinDialog({required this.title, required this.subtitle, this.problem});
  final String title;
  final String subtitle;
  final String? problem;

  @override
  State<_PinDialog> createState() => _PinDialogState();
}

class _PinDialogState extends State<_PinDialog> {
  final _pin = TextEditingController();

  @override
  void dispose() {
    _pin.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(widget.title),
    content: Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(widget.subtitle),
        const SizedBox(height: 16),
        PinField(controller: _pin, label: 'Your 6-digit PIN', error: widget.problem, onChanged: () => setState(() {})),
      ],
    ),
    actions: [
      TextButton(onPressed: () => Navigator.pop(context), child: const Text('Cancel')),
      FilledButton(
        style: FilledButton.styleFrom(minimumSize: const Size(96, 44)),
        onPressed: _pin.text.length == 6 ? () => Navigator.pop(context, _pin.text) : null,
        child: const Text('Approve'),
      ),
    ],
  );
}

class PinField extends StatelessWidget {
  const PinField({super.key, required this.controller, required this.label, required this.onChanged, this.error});
  final TextEditingController controller;
  final String label;
  final String? error;
  final VoidCallback onChanged;

  @override
  Widget build(BuildContext context) => TextField(
    controller: controller,
    autofocus: true,
    obscureText: true,
    enableSuggestions: false,
    autocorrect: false,
    keyboardType: TextInputType.number,
    maxLength: 6,
    inputFormatters: [FilteringTextInputFormatter.digitsOnly],
    decoration: InputDecoration(labelText: label, errorText: error, counterText: ''),
    onChanged: (_) => onChanged(),
  );
}

/// Chooses a PIN: the first one after signup, or a new one ([change]).
class PinScreen extends StatefulWidget {
  const PinScreen({super.key, required this.change});
  final bool change;

  @override
  State<PinScreen> createState() => _PinScreenState();
}

class _PinScreenState extends State<PinScreen> {
  final _pin = TextEditingController();
  final _again = TextEditingController();

  @override
  void dispose() {
    _pin.dispose();
    _again.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final api = AppScope.of(context).api;
    if (_pin.text != _again.text) throw ApiException(422, 'pin_mismatch');
    if (!widget.change) {
      await api.setPin(_pin.text);
    } else {
      final idem = Api.newIdempotencyKey();
      final approval = await api.approvePinChange(idem);
      if (!mounted) return;
      final done = await withApproval(
        context,
        approval,
        title: 'Change your PIN',
        subtitle: approval.biometric ? 'Confirm it\'s you' : 'Enter your current PIN',
        run: (h) async {
          await api.changePin(_pin.text, idem, h);
          return true;
        },
      );
      if (done != true) return;
    }
    if (mounted) Navigator.pop(context, true);
  }

  @override
  Widget build(BuildContext context) {
    final ready = _pin.text.length == 6 && _again.text.length == 6;
    return FormPage(
      title: widget.change ? 'Choose a new PIN' : 'Create your PIN',
      subtitle:
          'You\'ll use it to approve payments when fingerprint isn\'t available. '
          'Avoid runs like 123456 and the end of your phone number. We never ask for it by phone or text.',
      children: [
        PinField(controller: _pin, label: 'New PIN', onChanged: () => setState(() {})),
        const SizedBox(height: 16),
        PinField(controller: _again, label: 'Enter it again', onChanged: () => setState(() {})),
        const SizedBox(height: 24),
        BusyButton(label: 'Save PIN', onPressed: ready ? _save : null),
      ],
    );
  }
}
