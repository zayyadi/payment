import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../money.dart';
import '../ui.dart';
import 'approve.dart';

final _amountFormatter = FilteringTextInputFormatter.allow(RegExp(r'[0-9.,]'));

class SendScreen extends StatefulWidget {
  const SendScreen({super.key});

  @override
  State<SendScreen> createState() => _SendScreenState();
}

class _SendScreenState extends State<SendScreen> {
  final _to = TextEditingController();
  final _amount = TextEditingController();

  // One key per payment: it changes only when the payee or amount changes.
  String _idem = Api.newIdempotencyKey();
  (String, int)? _details;

  // Set when a send got no clear answer. The money may have moved, so the form
  // locks and the only action is to ask again with the same key and approval.
  Map<String, String>? _unconfirmed;

  @override
  void dispose() {
    _to.dispose();
    _amount.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    final api = AppScope.of(context).api;
    if (_unconfirmed != null) return _send(api, _unconfirmed!);
    final kobo = parseNairaToKobo(_amount.text);
    final handle = _to.text.trim().replaceFirst('@', '').toLowerCase();
    if (kobo == null || handle.isEmpty) {
      showError(context, ApiException(422, kobo == null ? 'invalid_amount' : 'unknown_recipient'));
      return;
    }
    if (_details != (handle, kobo)) {
      _details = (handle, kobo);
      _idem = Api.newIdempotencyKey();
    }
    final approval = await api.approveTransfer(handle, kobo, _idem);
    if (!mounted) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Check the details'),
        content: Text(
          'Send ${formatNaira(kobo)} to @$handle?\n\nFee: ₦0.00\n\nTransfers are instant and can\'t be undone.',
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('Cancel')),
          FilledButton(
            style: FilledButton.styleFrom(minimumSize: const Size(96, 44)),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Approve'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    await withApproval(
      context,
      approval,
      title: 'Send ${formatNaira(kobo)}',
      subtitle: 'To @$handle',
      run: (h) => _send(api, h),
    );
  }

  Future<void> _send(Api api, Map<String, String> headers) async {
    final (handle, kobo) = _details!;
    final Map<String, dynamic> p;
    try {
      p = await api.transfer(handle, kobo, _idem, headers);
    } on ApiException catch (e) {
      if (mounted) setState(() => _unconfirmed = e.outcomeUnknown ? headers : null);
      if (e.outcomeUnknown) return; // the page explains it
      rethrow;
    }
    if (mounted) await showResult(context, p, 'Sent ${formatNaira(kobo)} to @$handle');
  }

  @override
  Widget build(BuildContext context) {
    final locked = _unconfirmed != null;
    return FormPage(
      title: 'Send money',
      children: [
        TextField(
          controller: _to,
          enabled: !locked,
          autocorrect: false,
          decoration: const InputDecoration(labelText: 'Recipient username', prefixText: '@'),
        ),
        const SizedBox(height: 16),
        TextField(
          controller: _amount,
          enabled: !locked,
          keyboardType: const TextInputType.numberWithOptions(decimal: true),
          inputFormatters: [_amountFormatter],
          decoration: const InputDecoration(labelText: 'Amount', prefixText: '₦ '),
        ),
        const SizedBox(height: 24),
        if (locked) ...[
          const Card(
            child: ListTile(
              leading: Icon(Icons.hourglass_top),
              title: Text("We don't know yet if this went through"),
              subtitle: Text('Check again when you have a connection. Checking never sends the money twice.'),
            ),
          ),
          const SizedBox(height: 16),
        ],
        BusyButton(label: locked ? 'Check again' : 'Continue', onPressed: _submit),
      ],
    );
  }
}

class TopUpScreen extends StatefulWidget {
  const TopUpScreen({super.key});

  @override
  State<TopUpScreen> createState() => _TopUpScreenState();
}

class _TopUpScreenState extends State<TopUpScreen> {
  final _amount = TextEditingController();
  final _idem = Api.newIdempotencyKey();

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    return FormPage(
      title: 'Add money',
      subtitle: 'Prototype: payments go to a simulated card processor, so no real card is charged.',
      children: [
        TextField(
          controller: _amount,
          autofocus: true,
          keyboardType: const TextInputType.numberWithOptions(decimal: true),
          inputFormatters: [_amountFormatter],
          decoration: const InputDecoration(labelText: 'Amount', prefixText: '₦ '),
        ),
        const SizedBox(height: 24),
        BusyButton(
          label: 'Add money',
          onPressed: () async {
            final kobo = parseNairaToKobo(_amount.text);
            if (kobo == null) {
              showError(context, ApiException(422, 'invalid_amount'));
              return;
            }
            final p = await api.signed(
              'POST',
              '/v1/topups',
              body: {'amount': kobo, 'channel': 'card'},
              idempotencyKey: _idem,
            );
            if (!context.mounted) return;
            await showResult(context, p, 'Added ${formatNaira(kobo)}');
          },
        ),
      ],
    );
  }
}

class VerifyScreen extends StatefulWidget {
  const VerifyScreen({super.key});

  @override
  State<VerifyScreen> createState() => _VerifyScreenState();
}

class _VerifyScreenState extends State<VerifyScreen> {
  final _bvn = TextEditingController();
  final _idem = Api.newIdempotencyKey();

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    return FormPage(
      title: 'Verify your identity',
      subtitle:
          'Your BVN raises your daily limit to ₦50,000. We keep only its last four digits.\n'
          'Prototype: checks are simulated; any 11 digits except all zeros pass.',
      children: [
        TextField(
          controller: _bvn,
          keyboardType: TextInputType.number,
          maxLength: 11,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          decoration: const InputDecoration(labelText: 'BVN (11 digits)'),
        ),
        const SizedBox(height: 16),
        BusyButton(
          label: 'Verify',
          onPressed: () async {
            await api.signed('POST', '/v1/kyc', body: {'bvn': _bvn.text}, idempotencyKey: _idem);
            if (context.mounted) Navigator.pop(context, true);
          },
        ),
      ],
    );
  }
}

/// Shows a payment's outcome. AWAITING_CONFIRMATION is not a failure: the
/// outcome is unknown and is resolved by the server (AGENTS.md §2.3).
Future<void> showResult(BuildContext context, Map<String, dynamic> p, String successText) async {
  final state = p['state'] as String? ?? '';
  final (icon, title, body) = switch (state) {
    'SUCCEEDED' => (Icons.check_circle, successText, 'Reference ${p['reference']}'),
    'AWAITING_CONFIRMATION' || 'PENDING' || 'INITIATED' => (
      Icons.hourglass_top,
      'Processing',
      "We're confirming this with the payment provider. Your balance updates when it's done; "
          "don't try again.",
    ),
    _ => (Icons.error_outline, "This didn't go through", (p['failure_reason'] as String?) ?? 'No money moved.'),
  };
  await showDialog<void>(
    context: context,
    builder: (ctx) => AlertDialog(
      icon: Icon(icon, size: 40),
      title: Text(title),
      content: Text(body),
      actions: [FilledButton(onPressed: () => Navigator.pop(ctx), child: const Text('Done'))],
    ),
  );
  if (context.mounted) Navigator.pop(context, true);
}
