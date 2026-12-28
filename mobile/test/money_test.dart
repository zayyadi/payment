import 'package:flutter_test/flutter_test.dart';
import 'package:payments_app/money.dart';

void main() {
  test('formats kobo as naira without floating point', () {
    expect(formatNaira(0), '₦0.00');
    expect(formatNaira(5), '₦0.05');
    expect(formatNaira(123456789), '₦1,234,567.89');
    expect(formatNaira(-250000), '-₦2,500.00');
    expect(formatNaira(100000000000), '₦1,000,000,000.00');
  });

  test('parses naira input into exact kobo', () {
    expect(parseNairaToKobo('1,500'), 150000);
    expect(parseNairaToKobo('1500.5'), 150050);
    expect(parseNairaToKobo('0.07'), 7);
    expect(parseNairaToKobo('₦ 20'), 2000);
    for (final bad in ['', '0', '0.00', '1.234', 'abc', '-5', '1e3', '12.']) {
      expect(parseNairaToKobo(bad), isNull, reason: bad);
    }
  });

  test('shows times in WAT', () {
    expect(formatWat('2026-12-26T23:30:00Z'), '27 Dec, 00:30');
    expect(formatWat('nonsense'), '');
  });
}
