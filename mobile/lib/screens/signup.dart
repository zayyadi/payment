import 'package:material_ui/material_ui.dart';

import '../ui.dart';
import 'code_entry.dart';

class SignupPhoneScreen extends StatefulWidget {
  const SignupPhoneScreen({super.key});

  @override
  State<SignupPhoneScreen> createState() => _SignupPhoneScreenState();
}

class _SignupPhoneScreenState extends State<SignupPhoneScreen> {
  final _phone = TextEditingController();

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    return FormPage(
      title: "What's your phone number?",
      subtitle: "We'll text you a code to confirm it's yours.",
      children: [
        TextField(
          controller: _phone,
          autofocus: true,
          keyboardType: TextInputType.phone,
          decoration: const InputDecoration(labelText: 'Phone number', hintText: '0801 234 5678', prefixText: '🇳🇬  '),
        ),
        const SizedBox(height: 24),
        BusyButton(
          label: 'Send code',
          onPressed: () async {
            var otpId = await api.signupStart(_phone.text);
            if (!context.mounted) return;
            await Navigator.push(
              context,
              MaterialPageRoute(
                builder: (_) => CodeEntryScreen(
                  phoneHint: _phone.text,
                  onResend: () async => otpId = await api.signupStart(_phone.text),
                  onSubmit: (code) async {
                    final token = await api.signupVerify(otpId, code);
                    if (!context.mounted) return;
                    await Navigator.push(
                      context,
                      MaterialPageRoute(builder: (_) => SignupProfileScreen(signupToken: token)),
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

class SignupProfileScreen extends StatefulWidget {
  const SignupProfileScreen({super.key, required this.signupToken});
  final String signupToken;

  @override
  State<SignupProfileScreen> createState() => _SignupProfileScreenState();
}

class _SignupProfileScreenState extends State<SignupProfileScreen> {
  final _handle = TextEditingController();
  final _password = TextEditingController();
  bool _hide = true;

  @override
  Widget build(BuildContext context) {
    final api = AppScope.of(context).api;
    return FormPage(
      title: 'Create your account',
      subtitle: 'People send you money using your username.',
      children: [
        TextField(
          controller: _handle,
          autocorrect: false,
          decoration: const InputDecoration(labelText: 'Username', prefixText: '@'),
        ),
        const SizedBox(height: 16),
        TextField(
          controller: _password,
          obscureText: _hide,
          decoration: InputDecoration(
            labelText: 'Password (at least 8 characters)',
            suffixIcon: IconButton(
              icon: Icon(_hide ? Icons.visibility : Icons.visibility_off),
              onPressed: () => setState(() => _hide = !_hide),
            ),
          ),
        ),
        const SizedBox(height: 24),
        BusyButton(
          label: 'Create account',
          onPressed: () async {
            await api.signupComplete(widget.signupToken, _handle.text, _password.text);
            if (context.mounted) backToRoot(context);
          },
        ),
        const SizedBox(height: 12),
        const Text(
          'This phone becomes your account\'s device. Its key is created in the phone\'s secure hardware '
          'and never leaves it.',
        ),
      ],
    );
  }
}
