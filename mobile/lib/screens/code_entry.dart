import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../ui.dart';

/// Asks for a 6-digit SMS code. In the prototype no SMS is sent: the code is
/// at /dev/sms on the server.
class CodeEntryScreen extends StatefulWidget {
  const CodeEntryScreen({super.key, required this.phoneHint, required this.onSubmit, this.onResend});
  final String phoneHint;
  final Future<void> Function(String code) onSubmit;
  final Future<void> Function()? onResend;

  @override
  State<CodeEntryScreen> createState() => _CodeEntryScreenState();
}

class _CodeEntryScreenState extends State<CodeEntryScreen> {
  final _code = TextEditingController();

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    return FormPage(
      title: 'Enter the code',
      subtitle:
          'We sent a 6-digit code to ${widget.phoneHint}. It expires in 5 minutes. '
          'Never share it with anyone.',
      children: [
        TextField(
          controller: _code,
          autofocus: true,
          keyboardType: TextInputType.number,
          maxLength: 6,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          style: const TextStyle(fontSize: 28, letterSpacing: 12, fontWeight: FontWeight.w600),
          textAlign: TextAlign.center,
          decoration: const InputDecoration(counterText: ''),
          onChanged: (_) => setState(() {}),
        ),
        const SizedBox(height: 16),
        BusyButton(label: 'Continue', onPressed: _code.text.length == 6 ? () => widget.onSubmit(_code.text) : null),
        if (widget.onResend != null)
          TextButton(
            onPressed: () async {
              try {
                await widget.onResend!();
                if (context.mounted) {
                  ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('New code sent.')));
                }
              } catch (e) {
                if (context.mounted) showError(context, e);
              }
            },
            child: const Text('Send a new code'),
          ),
        const SizedBox(height: 16),
        Card(
          child: Padding(
            padding: const EdgeInsets.all(12),
            child: Text('Prototype: no SMS is sent. Open ${api.baseUrl}/dev/sms in a browser to read the code.'),
          ),
        ),
      ],
    );
  }
}
