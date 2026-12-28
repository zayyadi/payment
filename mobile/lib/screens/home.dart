import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../money.dart';
import '../ui.dart';
import 'approve.dart';
import 'money_screens.dart';
import 'pin_reset.dart';

class HomeScreen extends StatefulWidget {
  const HomeScreen({super.key});

  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> {
  Map<String, dynamic>? _me;
  List<dynamic> _lines = const [];
  bool _showBalance = true;
  Object? _error;
  bool _askedForPin = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_me == null && _error == null) _load();
  }

  Future<void> _load() async {
    final api = AppScope.of(context).api;
    try {
      final me = await api.get('/v1/me');
      final from = DateTime.now().toUtc().subtract(const Duration(days: 90)).toIso8601String();
      final st = await api.get('/v1/statements?from=${Uri.encodeQueryComponent(from)}');
      if (!mounted) return;
      setState(() {
        _me = me;
        _lines = ((st['lines'] as List?) ?? const []).reversed.toList();
        _error = null;
      });
      final approval = me['approval'] as Map<String, dynamic>?;
      if (approval?['pin_setup_open'] == true && !_askedForPin) {
        _askedForPin = true;
        await _open(const PinScreen(change: false));
      }
    } on SessionExpired {
      // AppState is cleared; the root shows the welcome screen.
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _open(Widget screen) async {
    final changed = await Navigator.push<bool>(context, MaterialPageRoute(builder: (_) => screen));
    if (changed == true) _load();
  }

  @override
  Widget build(BuildContext context) {
    final state = AppScope.of(context);
    final scheme = Theme.of(context).colorScheme;
    final t = Theme.of(context).textTheme;
    final user = _me?['user'] as Map<String, dynamic>?;
    final balance = _me?['balance_kobo'] as int?;
    final tier = user?['kyc_tier'] as int? ?? 0;

    return Scaffold(
      appBar: AppBar(
        title: Text(user == null ? '' : 'Hi, @${user['handle']}'),
        actions: [
          PopupMenuButton<String>(
            onSelected: (v) async {
              try {
                switch (v) {
                  case 'logout':
                    await state.api.logout();
                  case 'logout_all':
                    await state.api.logout(everywhere: true);
                  case 'pin':
                    final a = _me?['approval'] as Map<String, dynamic>?;
                    await _open(PinScreen(change: a?['pin_setup_open'] != true));
                  case 'reset_pin':
                    await _open(const ResetPinScreen());
                  case 'server':
                    await showServerDialog(context);
                }
              } catch (e) {
                if (context.mounted && e is! SessionExpired) showError(context, e);
              }
            },
            itemBuilder: (_) => const [
              PopupMenuItem(value: 'pin', child: Text('Change PIN')),
              PopupMenuItem(value: 'reset_pin', child: Text('Forgot PIN')),
              PopupMenuItem(value: 'logout', child: Text('Log out')),
              PopupMenuItem(value: 'logout_all', child: Text('Log out everywhere')),
              PopupMenuItem(value: 'server', child: Text('Server address')),
            ],
          ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          padding: const EdgeInsets.all(16),
          children: [
            Card(
              color: scheme.primary,
              child: Padding(
                padding: const EdgeInsets.all(20),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Text('Wallet balance', style: t.titleSmall?.copyWith(color: scheme.onPrimary)),
                        const Spacer(),
                        IconButton(
                          tooltip: _showBalance ? 'Hide balance' : 'Show balance',
                          color: scheme.onPrimary,
                          icon: Icon(_showBalance ? Icons.visibility_off_outlined : Icons.visibility_outlined),
                          onPressed: () => setState(() => _showBalance = !_showBalance),
                        ),
                      ],
                    ),
                    Text(
                      balance == null ? '—' : (_showBalance ? formatNaira(balance) : '₦ • • • • •'),
                      style: t.headlineLarge?.copyWith(color: scheme.onPrimary, fontWeight: FontWeight.w700),
                    ),
                  ],
                ),
              ),
            ),
            const SizedBox(height: 12),
            if (_error != null)
              Card(
                child: ListTile(
                  leading: const Icon(Icons.cloud_off),
                  title: Text(describeError(_error!)),
                  trailing: TextButton(onPressed: _load, child: const Text('Retry')),
                ),
              ),
            if (user != null && tier == 0)
              Card(
                color: scheme.tertiaryContainer,
                child: ListTile(
                  leading: const Icon(Icons.verified_user_outlined),
                  title: const Text('Verify your identity'),
                  subtitle: const Text('Add your BVN or NIN to send and add money.'),
                  onTap: () => _open(const VerifyScreen()),
                ),
              ),
            Row(
              children: [
                Expanded(
                  child: _Action(icon: Icons.add, label: 'Add money', onTap: () => _open(const TopUpScreen())),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: _Action(icon: Icons.arrow_upward, label: 'Send', onTap: () => _open(const SendScreen())),
                ),
              ],
            ),
            const SizedBox(height: 20),
            Text('Recent activity', style: t.titleMedium?.copyWith(fontWeight: FontWeight.w600)),
            const SizedBox(height: 8),
            if (_me != null && _lines.isEmpty)
              const Padding(
                padding: EdgeInsets.all(24),
                child: Center(child: Text('No transactions yet.')),
              ),
            for (final l in _lines.cast<Map<String, dynamic>>())
              ListTile(
                contentPadding: EdgeInsets.zero,
                leading: CircleAvatar(
                  backgroundColor: l['direction'] == 'credit'
                      ? scheme.primaryContainer
                      : scheme.surfaceContainerHighest,
                  child: Icon(l['direction'] == 'credit' ? Icons.south_west : Icons.north_east, size: 18),
                ),
                title: Text(l['direction'] == 'credit' ? 'Money in' : 'Money out'),
                subtitle: Text(
                  '${formatWat(l['created_at'] as String)} WAT · ${l['reference']}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                trailing: Text(
                  '${l['direction'] == 'credit' ? '+' : '−'}${formatNaira(l['amount'] as int)}',
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: l['direction'] == 'credit' ? scheme.primary : scheme.onSurface,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _Action extends StatelessWidget {
  const _Action({required this.icon, required this.label, required this.onTap});
  final IconData icon;
  final String label;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return Card(
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: 18),
          child: Column(children: [Icon(icon), const SizedBox(height: 6), Text(label)]),
        ),
      ),
    );
  }
}
