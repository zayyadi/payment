import 'package:material_ui/material_ui.dart';

import 'app_state.dart';
import 'screens/home.dart';
import 'screens/welcome.dart';
import 'ui.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  final state = AppState();
  state.load();
  runApp(AppScope(state: state, child: const PaymentsApp()));
}

class PaymentsApp extends StatelessWidget {
  const PaymentsApp({super.key});

  @override
  Widget build(BuildContext context) {
    final state = AppScope.of(context);
    return MaterialApp(
      title: 'Payments',
      debugShowCheckedModeBanner: false,
      theme: appTheme(),
      home: !state.loaded
          ? const Scaffold(body: Center(child: CircularProgressIndicator()))
          : state.signedIn
          ? const HomeScreen()
          : const WelcomeScreen(),
    );
  }
}
