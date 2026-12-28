import 'package:material_ui/material_ui.dart';

import 'api.dart';
import 'app_state.dart';
import 'security.dart';

/// Makes [AppState] reachable from any widget and rebuilds dependents on change.
class AppScope extends InheritedNotifier<AppState> {
  const AppScope({super.key, required AppState state, required super.child}) : super(notifier: state);

  static AppState of(BuildContext context) => context.dependOnInheritedWidgetOfExactType<AppScope>()!.notifier!;
}

const brandGreen = Color(0xFF0B6E4F);

ThemeData appTheme() {
  final scheme = ColorScheme.fromSeed(seedColor: brandGreen);
  return ThemeData(
    colorScheme: scheme,
    useMaterial3: true,
    inputDecorationTheme: InputDecorationTheme(
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(12)),
      filled: true,
      fillColor: scheme.surfaceContainerHighest.withValues(alpha: 0.4),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        minimumSize: const Size.fromHeight(52),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
        textStyle: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
      ),
    ),
  );
}

/// Plain-language text for server error codes.
String describeError(Object e) {
  if (e is SessionExpired) return 'Your session ended. Please log in again.';
  if (e is ApprovalFailed) {
    return switch (e.code) {
      'biometric_lockout' => 'Too many fingerprint tries. Unlock your phone with its PIN, then try again.',
      'biometric_unavailable' => 'Add a fingerprint in your phone settings to approve payments.',
      _ => "Your phone couldn't approve this. Please try again.",
    };
  }
  if (e is! ApiException) return 'Something went wrong. Please try again.';
  const messages = {
    'network_unreachable': "Can't reach the server. Check the server address and your connection.",
    'invalid_phone': 'Enter a Nigerian mobile number, like 0801 234 5678.',
    'invalid_code': "That code isn't right, or it has expired.",
    'too_many_attempts': 'Too many wrong codes. Ask for a new one.',
    'rate_limited': 'Too many codes sent to this number. Wait 15 minutes and try again.',
    'sms_unavailable': "We can't send codes right now. Try again later.",
    'invalid_signup_token': 'This sign-up took too long. Please start again.',
    'handle_taken': 'That username is taken. Try another.',
    'phone_taken': 'This number already has an account. Log in instead.',
    'invalid_handle': 'Usernames are 3–30 letters, numbers or _.',
    'invalid_password': 'Passwords need at least 8 characters.',
    'invalid_credentials': "Those details don't match an account.",
    'security_hold': 'For your safety, security changes are blocked on this account for now.',
    'enrollment_invalid': 'This sign-in has expired or was cancelled. Please log in again.',
    'approval_mismatch': "The payment details didn't match, so nothing was sent. Please try again.",
    'approval_expired': 'That took too long, so nothing was sent. Please try again.',
    'approval_invalid': "This phone's approval wasn't accepted. Please try again.",
    'no_approval_method': 'Set up a PIN or fingerprint before you send money.',
    'too_many_approvals': 'Too many tries. Wait a few minutes and try again.',
    'pin_only_limit_exceeded': "This would go over today's limit for payments approved this way.",
    'cannot_send_to_self': "You can't send money to yourself.",
    'weak_pin': 'That PIN is too easy to guess. Try another.',
    'pin_mismatch': "Those PINs don't match.",
    'pin_locked': 'Your PIN is locked after 5 wrong tries. Choose "Forgot PIN" in the menu to reset it.',
    'wrong_password': "That password isn't right.",
    'pin_reset_invalid': 'This PIN reset has ended. If your new PIN doesn\'t work, start again.',
    'pin_already_set': 'You already have a PIN.',
    'pin_setup_closed': 'The time to create a PIN has passed. Choose "Forgot PIN" in the menu.',
    'withdrawals_unavailable': "Withdrawals aren't available yet.",
    'insufficient_funds': "You don't have enough money for this.",
    'unknown_recipient': "We couldn't find that username.",
    'invalid_amount': 'Enter an amount greater than zero.',
    'wallet_frozen': 'This wallet is frozen. Contact support.',
    'device_proof_required': "This phone couldn't prove it's yours. Log in again.",
    'device_not_active': 'This phone is no longer signed in to your account.',
    'kyc_required': 'Verify your identity first to send or add money.',
    'limit_exceeded': "This would go over today's limit for your account level.",
    'invalid_bvn': 'A BVN is 11 digits.',
    'invalid_nin': 'A NIN is 11 digits.',
    'verification_failed': "We couldn't verify that number.",
  };
  return messages[e.code] ?? 'Something went wrong (${e.code}).';
}

void showError(BuildContext context, Object e) {
  ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(content: Text(describeError(e))));
}

/// A full-width primary button that shows a spinner while [onPressed] runs.
class BusyButton extends StatefulWidget {
  const BusyButton({super.key, required this.label, required this.onPressed});
  final String label;
  final Future<void> Function()? onPressed;

  @override
  State<BusyButton> createState() => _BusyButtonState();
}

class _BusyButtonState extends State<BusyButton> {
  bool _busy = false;

  @override
  Widget build(BuildContext context) {
    return FilledButton(
      onPressed: _busy || widget.onPressed == null
          ? null
          : () async {
              setState(() => _busy = true);
              try {
                await widget.onPressed!();
              } catch (e) {
                if (context.mounted) showError(context, e);
              } finally {
                if (mounted) setState(() => _busy = false);
              }
            },
      child: _busy
          ? const SizedBox(height: 22, width: 22, child: CircularProgressIndicator(strokeWidth: 2.5))
          : Text(widget.label),
    );
  }
}

/// A padded, scrollable form page.
class FormPage extends StatelessWidget {
  const FormPage({super.key, required this.title, this.subtitle, required this.children});
  final String title;
  final String? subtitle;
  final List<Widget> children;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context).textTheme;
    return Scaffold(
      appBar: AppBar(),
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(24, 8, 24, 24),
          children: [
            Text(title, style: t.headlineSmall?.copyWith(fontWeight: FontWeight.w700)),
            if (subtitle != null) ...[
              const SizedBox(height: 8),
              Text(subtitle!, style: t.bodyLarge?.copyWith(color: Theme.of(context).colorScheme.onSurfaceVariant)),
            ],
            const SizedBox(height: 24),
            ...children,
          ],
        ),
      ),
    );
  }
}

Future<void> showServerDialog(BuildContext context) async {
  final state = AppScope.of(context);
  final controller = TextEditingController(text: state.api.baseUrl);
  await showDialog<void>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: const Text('Server address'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text('Emulator: http://10.0.2.2:8080\nPhone on Wi-Fi: http://<your computer\'s IP>:8080'),
          const SizedBox(height: 12),
          TextField(controller: controller, keyboardType: TextInputType.url, autocorrect: false),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('Cancel')),
        TextButton(
          onPressed: () async {
            await state.setServer(controller.text);
            if (ctx.mounted) Navigator.pop(ctx);
          },
          child: const Text('Save'),
        ),
      ],
    ),
  );
}

/// Returns to the root (which shows Home once signed in).
void backToRoot(BuildContext context) => Navigator.of(context).popUntil((r) => r.isFirst);
